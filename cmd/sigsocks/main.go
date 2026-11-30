// Command sigsocks runs a browser through a Unix-socket SOCKS5 proxy that
// accepts only that browser's code signature.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/darinpp/sigsocks/internal/browser"
)

const (
	exitError          = 1
	exitUsage          = 2
	exitAlreadyRunning = 3
)

func main() { os.Exit(run(os.Args[1:])) }

func usage(w io.Writer) {
	fmt.Fprintf(w, `Usage:
  sigsocks launch [flags] BROWSER [browser args...]
      Start the browser with its own profile and proxy. Stops when the browser quits.
  sigsocks app [flags] BROWSER [browser args...]
      Make an app in ~/Applications that runs launch with these flags.
  sigsocks serve -browser BROWSER [flags]
      Run only the proxy, until Ctrl-C.

BROWSER is a preset (%s) or an app path, e.g. ~/Applications/LibreWolf.app.
Run "sigsocks launch -h", "sigsocks app -h" or "sigsocks serve -h" for flags.
`, strings.Join(browser.Names(), ", "))
}

func run(args []string) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitError
	}
	if len(args) == 0 {
		usage(os.Stderr)
		return exitUsage
	}
	switch args[0] {
	case "launch":
		return runLaunch(home, args[1:])
	case "app":
		return runApp(home, args[1:])
	case "serve":
		return runServe(home, args[1:])
	case "-h", "-help", "--help", "help":
		usage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "sigsocks: unknown command %q\n\n", args[0])
		usage(os.Stderr)
		return exitUsage
	}
}

// parse parses a subcommand's flags and returns false with the exit status when
// the command should stop.
func parse(fs *flag.FlagSet, args []string) (ok bool, status int) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return false, 0
		}
		return false, exitUsage
	}
	return true, 0
}

func defaultLog(home string) string { return filepath.Join(home, "Library/Logs/sigsocks.log") }

const logUsage = "log file `path`, or - for stderr only. Also copied to stderr when it is a terminal"

// openLog appends to path ("-" for stderr only), also writing to stderr when it
// is a terminal.
func openLog(path, prefix string) (logger *log.Logger, toStderr bool, closeLog func(), err error) {
	flags := log.LstdFlags | log.Lmsgprefix
	if path == "-" {
		return log.New(os.Stderr, prefix, flags), true, func() {}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, nil, err
	}
	var w io.Writer = f
	if fi, err := os.Stderr.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		w, toStderr = io.MultiWriter(f, os.Stderr), true
	}
	return log.New(w, prefix, flags), toStderr, func() { f.Close() }, nil
}

// expandHome turns a leading ~/ into the home folder.
func expandHome(home, p string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}
