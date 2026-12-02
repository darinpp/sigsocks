package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/darinpp/sigsocks/internal/browser"
	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/darinpp/sigsocks/internal/server"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// runServe runs only the proxy, until SIGINT or SIGTERM.
func runServe(home string, args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	var browsers, requirements listFlag
	socket := fs.String("socket", filepath.Join(home, ".local/state/sigsocks/socks.sock"), "Unix socket `path` (absolute, no spaces, at most 103 bytes)")
	logPath := fs.String("log", defaultLog(home), logUsage)
	fs.Var(&browsers, "browser", "browser to accept: a preset ("+strings.Join(browser.Names(), ", ")+") or an app path. Repeatable")
	fs.Var(&requirements, "requirement", "code `requirement` to accept, e.g. the designated requirement printed by codesign -d -r- Some.app. Repeatable")
	pf := addProxyFlags(fs)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: sigsocks serve -browser NAME|APP [-browser ...] [-requirement REQ ...] [flags]\n\nRuns only the proxy, until Ctrl-C.\n\n")
		fs.PrintDefaults()
	}
	if ok, status := parse(fs, args); !ok {
		return status
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}

	rules, err := buildRules(home, browsers, requirements)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitUsage
	}
	eg, err := pf.egress()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitUsage
	}
	logger, _, closeLog, err := openLog(expandHome(home, *logPath), "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitError
	}
	defer closeLog()
	eg.LogSwitches(logger.Printf)

	checker, err := peer.NewSecChecker(rules)
	if err != nil {
		logger.Print(err)
		return exitUsage
	}
	defer checker.Close()

	path := expandHome(home, *socket)
	srv, err := server.Listen(server.Config{
		SocketPath: path,
		Gate:       peer.NewGate(checker),
		Log:        logger,
		Verbose:    pf.verbose,
		Handler:    socksHandler(eg, logger, pf.verbose, nil),
	})
	if errors.Is(err, server.ErrAlreadyRunning) {
		logger.Printf("not starting: %v (%s)", err, path)
		return exitAlreadyRunning
	}
	if err != nil {
		logger.Printf("not starting: %v", err)
		return exitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	names := make([]string, len(rules))
	for i, r := range rules {
		names[i] = r.Name
	}
	logger.Printf("listening pid=%d socket=%s accepting=%s interface=%s dns=%s", os.Getpid(), path,
		strings.Join(names, ","), eg.Interface(), eg.DNS())
	if err := srv.Run(ctx); err != nil {
		logger.Printf("stopped: %v", err)
		return exitError
	}
	logger.Printf("stopped")
	return 0
}

// buildRules turns -browser and -requirement values into peer rules.
func buildRules(home string, browsers, requirements []string) ([]peer.Rule, error) {
	var rules []peer.Rule
	seen := map[string]bool{}
	for _, v := range browsers {
		b, err := browser.Resolve(expandHome(home, v))
		if err != nil {
			return nil, err
		}
		if !seen[b.Name] {
			seen[b.Name] = true
			rules = append(rules, peer.Rule{Name: b.Name, Requirement: b.Requirement})
		}
	}
	for i, req := range requirements {
		rules = append(rules, peer.Rule{Name: fmt.Sprintf("custom%d", i+1), Requirement: req})
	}
	if len(rules) == 0 {
		return nil, errors.New("no browser chosen: give -browser (" + strings.Join(browser.Names(), ", ") + ", or an app path) or -requirement")
	}
	return rules, nil
}
