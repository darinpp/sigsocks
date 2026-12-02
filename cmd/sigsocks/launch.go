package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/darinpp/sigsocks/internal/browser"
	"github.com/darinpp/sigsocks/internal/egress"
	"github.com/darinpp/sigsocks/internal/launch"
	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/darinpp/sigsocks/internal/procwatch"
	"github.com/darinpp/sigsocks/internal/profile"
	"github.com/darinpp/sigsocks/internal/server"
)

// browserQuitTimeout is how long a stopping sigsocks waits for the browser to
// quit before killing it.
const browserQuitTimeout = 10 * time.Second

type launchOpts struct {
	browser     browser.Browser
	browserArgs []string
	profile     string
	socket      string
	logPath     string
	linger      time.Duration
	foreground  bool
	menu        bool
	verbose     bool
	egress      *egress.Egress
}

// startError is a startup failure and the exit status that goes with it.
type startError struct {
	status int
	msg    string
}

func (e *startError) Error() string { return e.msg }

// runLaunch starts a browser with its own profile and proxy, and stops the
// proxy when the browser is gone.
func runLaunch(home string, args []string) int {
	o, status, ok := parseLaunch(home, args)
	if !ok {
		return status
	}
	ready := takeReadyPipe()
	if ready == nil && !o.foreground {
		return detach(append([]string{"launch"}, args...), o.browser.Name, o.logPath)
	}

	logger, toStderr, closeLog, err := openLog(o.logPath, "["+o.browser.Name+"] ")
	if err != nil {
		msg := "opening log: " + err.Error()
		fmt.Fprintln(os.Stderr, "sigsocks:", msg)
		ready.report(exitError, msg)
		return exitError
	}
	defer closeLog()

	s, err := startSession(o, logger)
	if err != nil {
		var se *startError
		if !errors.As(err, &se) {
			se = &startError{exitError, err.Error()}
		}
		if se.status == exitAlreadyRunning {
			msg, err := openInRunning(o, handoffWait)
			if err == nil {
				logger.Print(msg)
				if !toStderr && ready == nil {
					fmt.Println("sigsocks:", msg)
				}
				ready.report(0, msg)
				return 0
			}
			se.msg += "; " + err.Error()
		}
		logger.Print(se.msg)
		if !toStderr && ready == nil {
			fmt.Fprintln(os.Stderr, "sigsocks:", se.msg)
		}
		ready.report(se.status, se.msg)
		return se.status
	}
	defer s.close()
	cmd, _ := s.child()
	stopHow := "quit " + o.browser.Name
	if o.menu {
		stopHow = "choose Quit in its menu bar item"
	}
	ready.report(0, fmt.Sprintf("%s is running (browser pid %d, sigsocks pid %d); %s to stop it. Log: %s",
		o.browser.Name, cmd.Process.Pid, os.Getpid(), stopHow, tildePath(home, o.logPath)))
	if o.menu {
		if m, err := newMenu(s); err != nil {
			logger.Printf("no menu bar item: %v", err)
		} else {
			// With a menu, sigsocks stays after the browser quits, so the
			// menu can start it again; Quit in the menu stops it.
			s.resident = true
			// The menu has to run on this goroutine, so the session waits on
			// another and ends the process, which removes the menu.
			go func() {
				status := s.wait()
				s.close()
				closeLog()
				os.Exit(status)
			}()
			m.Run()
			select {} // AppKit stopped its loop; the session still ends the process
		}
	}
	return s.wait()
}

// launchFlags are the launch flags, which app takes too.
type launchFlags struct {
	profile    *string
	socket     *string
	log        *string
	linger     *time.Duration
	foreground bool
	menu       *bool
	proxy      *proxyFlags
}

func addLaunchFlags(fs *flag.FlagSet, home string) *launchFlags {
	lf := &launchFlags{
		profile: fs.String("profile", "", "profile `folder` (default ~/Library/Application Support/sigsocks/BROWSER-profile)"),
		socket:  fs.String("socket", "", "Unix socket `path` (default ~/.local/state/sigsocks/PROFILE.sock, named after the profile folder)"),
		log:     fs.String("log", defaultLog(home), logUsage),
		menu:    fs.Bool("menu", true, "show a menu bar item, which keeps sigsocks running after the browser quits: it can open a new window, starting the browser if need be, or quit"),
		linger:  fs.Duration("linger", launch.DefaultLinger, "keep the proxy this long after the last browser process exits, so a browser that restarts itself can reconnect"),
	}
	fs.BoolVar(&lf.foreground, "f", false, "stay in the foreground, logging to the terminal; Ctrl-C quits the browser and stops")
	fs.BoolVar(&lf.foreground, "foreground", false, "same as -f")
	lf.proxy = addProxyFlags(fs)
	return lf
}

// parseLaunch reads and checks the flags before sigsocks goes to the
// background.
func parseLaunch(home string, args []string) (o *launchOpts, status int, ok bool) {
	fs := flag.NewFlagSet("launch", flag.ContinueOnError)
	lf := addLaunchFlags(fs, home)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sigsocks launch [flags] BROWSER [browser args...]

Starts BROWSER with its own profile, pointed at its own proxy, and stops the
proxy when the browser quits. Runs in the background unless -f is given.
BROWSER is a preset (%s) or an app path.
Arguments after BROWSER go to the browser, e.g. a URL.

`, strings.Join(browser.Names(), ", "))
		fs.PrintDefaults()
	}
	if ok, status := parse(fs, args); !ok {
		return nil, status, false
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return nil, exitUsage, false
	}
	return lf.opts(home, fs.Args())
}

// opts checks the parsed flags and args, which are BROWSER and its arguments.
func (lf *launchFlags) opts(home string, args []string) (o *launchOpts, status int, ok bool) {
	fail := func(status int, format string, a ...any) (*launchOpts, int, bool) {
		fmt.Fprintf(os.Stderr, "sigsocks: "+format+"\n", a...)
		return nil, status, false
	}

	b, err := browser.Resolve(expandHome(home, args[0]))
	if err != nil {
		return fail(exitUsage, "%v", err)
	}
	if _, err := os.Stat(b.ExecutablePath()); err != nil {
		return fail(exitError, "%s not found at %s; install it or give its app path", b.Name, b.App)
	}
	eg, err := lf.proxy.egress()
	if err != nil {
		return fail(exitUsage, "%v", err)
	}
	o = &launchOpts{
		browser:     b,
		browserArgs: args[1:],
		profile:     expandHome(home, *lf.profile),
		socket:      expandHome(home, *lf.socket),
		logPath:     expandHome(home, *lf.log),
		linger:      *lf.linger,
		foreground:  lf.foreground,
		menu:        *lf.menu,
		verbose:     lf.proxy.verbose,
		egress:      eg,
	}
	if o.profile == "" {
		o.profile = filepath.Join(home, "Library/Application Support/sigsocks", b.Name+"-profile")
	}
	if o.socket == "" {
		o.socket = filepath.Join(home, ".local/state/sigsocks", profile.SocketName(o.profile))
	}
	if err := server.ValidateSocketPath(o.socket); err != nil {
		return fail(exitUsage, "%v", err)
	}
	return o, 0, true
}

type session struct {
	o          *launchOpts
	logger     *log.Logger
	checker    *peer.SecChecker
	watcher    *procwatch.Watcher
	stopServer context.CancelFunc
	serverDone chan error

	// resident keeps sigsocks running after the browser quits, until it is
	// told to stop; set before wait is called.
	resident bool

	mu          sync.Mutex // guards cmd and childExited, which startBrowser replaces
	cmd         *exec.Cmd
	childExited chan struct{}
}

// startSession claims the socket, prepares the profile, and starts the proxy
// and the browser.
func startSession(o *launchOpts, logger *log.Logger) (*session, error) {
	s := &session{o: o, logger: logger}
	o.egress.LogSwitches(logger.Printf)
	var err error
	if s.checker, err = peer.NewSecChecker([]peer.Rule{{Name: o.browser.Name, Requirement: o.browser.Requirement}}); err != nil {
		return nil, err
	}
	if s.watcher, err = procwatch.New(); err != nil {
		s.checker.Close()
		return nil, err
	}
	srv, err := server.Listen(server.Config{
		SocketPath: o.socket,
		Gate:       peer.NewGate(s.checker),
		Log:        logger,
		Verbose:    o.verbose,
		Handler: socksHandler(o.egress, logger, o.verbose, func(p peer.Result) {
			if err := s.watcher.Add(p.PID); err != nil {
				logger.Printf("watching pid %d: %v", p.PID, err)
			}
		}),
	})
	if err != nil {
		s.close()
		if errors.Is(err, server.ErrAlreadyRunning) {
			return nil, &startError{exitAlreadyRunning, fmt.Sprintf("%s is already running with profile %q (socket %s)", o.browser.Name, o.profile, o.socket)}
		}
		return nil, fmt.Errorf("not starting: %w", err)
	}
	if err := profile.Prepare(o.profile, o.socket); err != nil {
		srv.Close()
		s.close()
		return nil, fmt.Errorf("preparing profile %q: %w", o.profile, err)
	}

	ctx, stop := context.WithCancel(context.Background())
	s.stopServer, s.serverDone = stop, make(chan error, 1)
	go func() { s.serverDone <- srv.Run(ctx) }()

	if err := s.startBrowser(o.browserArgs); err != nil {
		stop()
		<-s.serverDone
		s.close()
		return nil, err
	}
	return s, nil
}

// startBrowser starts the browser as a child of this process, with -no-remote
// so it can't hand its work to some other running browser.
func (s *session) startBrowser(args []string) error {
	o := s.o
	cmd := exec.Command(o.browser.ExecutablePath(), append([]string{"-profile", o.profile, "-no-remote"}, args...)...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", o.browser.ExecutablePath(), err)
	}
	exited := make(chan struct{})
	s.mu.Lock()
	s.cmd, s.childExited = cmd, exited
	s.mu.Unlock()
	s.logger.Printf("started %s pid=%d profile=%q socket=%s interface=%s dns=%s", o.browser.ExecutablePath(),
		cmd.Process.Pid, o.profile, o.socket, o.egress.Interface(), o.egress.DNS())
	go func() {
		err := cmd.Wait()
		s.logger.Printf("browser pid=%d exited (%v)", cmd.Process.Pid, exitDescription(err))
		close(exited)
	}()
	return nil
}

// child returns the browser this session started last, and a channel that is
// closed when it has exited.
func (s *session) child() (*exec.Cmd, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmd, s.childExited
}

// newWindow opens a new browser window, starting the browser first if it
// isn't running.
func (s *session) newWindow() (string, error) {
	if !profileInUse(s.o.profile) {
		if err := s.startBrowser(nil); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s wasn't running with profile %q; started it", s.o.browser.Name, s.o.profile), nil
	}
	o := *s.o
	o.browserArgs = nil // the arguments it started with, e.g. a URL, are not for every window
	return openInRunning(&o, handoffWait)
}

// profileInUse is profile.InUse, replaced in tests.
var profileInUse = profile.InUse

// handoffWait is how long a second launch waits for the browser it starts to
// pass its arguments to the running browser and exit.
const handoffWait = 10 * time.Second

// openInRunning starts the browser with o's profile and arguments, which the
// browser already running with that profile opens in a new window. If no
// browser has the profile open, which happens while sigsocks stays up after
// the browser quits, it starts one with -no-remote instead: without it the
// browser could hand the window to some other running browser, outside the
// proxy.
func openInRunning(o *launchOpts, wait time.Duration) (string, error) {
	prepared, err := profile.Prepared(o.profile, o.socket)
	if err != nil {
		return "", fmt.Errorf("not opening a window: %w", err)
	}
	if !prepared {
		return "", fmt.Errorf("not opening a window: the profile's user.js doesn't end with the block for %s", o.socket)
	}
	args := []string{"-profile", o.profile}
	running := profileInUse(o.profile)
	if !running {
		args = append(args, "-no-remote")
	}
	cmd := exec.Command(o.browser.ExecutablePath(), append(args, o.browserArgs...)...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("opening a window: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	if !running {
		return fmt.Sprintf("%s wasn't running with profile %q; started it (pid %d)", o.browser.Name, o.profile, cmd.Process.Pid), nil
	}
	select {
	case err := <-exited:
		if err != nil {
			return "", fmt.Errorf("opening a window: %s exited with %s", o.browser.Name, exitDescription(err))
		}
		return fmt.Sprintf("%s is already running with profile %q; opened a new window", o.browser.Name, o.profile), nil
	case <-time.After(wait):
		return fmt.Sprintf("%s is already running with profile %q; started it again (pid %d), which hasn't exited after %v",
			o.browser.Name, o.profile, cmd.Process.Pid, wait), nil
	}
}

// wait runs until the session is over, then stops the proxy.
func (s *session) wait() int {
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	if s.resident {
		<-sigCtx.Done()
	} else {
		_, exited := s.child()
		launch.Wait(sigCtx, exited, s.watcher, s.o.linger, s.logger.Printf)
	}

	if sigCtx.Err() != nil {
		cmd, exited := s.child()
		select {
		case <-exited:
			s.logger.Printf("stop requested")
		default:
			s.logger.Printf("stop requested; asking the browser to quit")
			cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(browserQuitTimeout):
				s.logger.Printf("browser still running after %v; killing it", browserQuitTimeout)
				cmd.Process.Kill()
				<-exited
			}
		}
	}

	s.stopServer()
	if err := <-s.serverDone; err != nil {
		s.logger.Printf("stopped: %v", err)
		return exitError
	}
	s.logger.Printf("stopped")
	return 0
}

func (s *session) close() {
	if s.watcher != nil {
		s.watcher.Close()
	}
	if s.checker != nil {
		s.checker.Close()
	}
}

func exitDescription(err error) string {
	if err == nil {
		return "status 0"
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return "signal " + ws.Signal().String()
		}
		return fmt.Sprintf("status %d", ee.ExitCode())
	}
	return err.Error()
}

// tildePath shortens a path under home to ~/..., for messages.
func tildePath(home, p string) string {
	if rest, ok := strings.CutPrefix(p, home+"/"); ok {
		return "~/" + rest
	}
	return p
}
