package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/darinpp/sigsocks/internal/appbundle"
	"github.com/darinpp/sigsocks/internal/browser"
)

// runApp makes an app that runs "sigsocks launch" with the given flags.
func runApp(home string, args []string) int {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	dir := fs.String("dir", "~/Applications", "`folder` to put the app in")
	name := fs.String("name", "", "app `name` (default \"BROWSER via sigsocks\", e.g. \"Firefox via sigsocks\")")
	lf := addLaunchFlags(fs, home)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sigsocks app [flags] BROWSER [browser args...]

Makes an app that runs "sigsocks launch" with these launch flags, BROWSER and
browser args. Opening it while the browser runs opens a new window in it.
BROWSER is a preset (%s) or an app path.

`, strings.Join(browser.Names(), ", "))
		fs.PrintDefaults()
	}
	if ok, status := parse(fs, args); !ok {
		return status
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return exitUsage
	}
	fail := func(status int, format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "sigsocks: "+format+"\n", a...)
		return status
	}
	if lf.foreground {
		return fail(exitUsage, "-f doesn't apply to an app, which has no terminal")
	}
	if strings.Contains(*name, "/") {
		return fail(exitUsage, "-name can't contain /")
	}
	o, status, ok := lf.opts(home, fs.Args())
	if !ok {
		return status
	}
	if *name == "" {
		*name = strings.TrimSuffix(filepath.Base(o.browser.App), ".app") + " via sigsocks"
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(exitError, "%v", err)
	}
	launchArgs, err := appLaunchArgs(fs, o)
	if err != nil {
		return fail(exitError, "%v", err)
	}
	icon, err := o.browser.IconPath()
	if err != nil {
		return fail(exitError, "%v", err)
	}
	path := filepath.Join(expandHome(home, *dir), *name+".app")
	if path, err = filepath.Abs(path); err != nil {
		return fail(exitError, "%v", err)
	}
	command := append([]string{exe, "launch"}, launchArgs...)
	if err := appbundle.Write(path, appbundle.Spec{Name: *name, Icon: icon, Command: command}); err != nil {
		return fail(exitError, "%v", err)
	}
	fmt.Printf("sigsocks: made %s, which runs %s launch %q\n", tildePath(home, path), exe, launchArgs)
	return 0
}

// appLaunchArgs returns the launch flags set in fs, with paths made absolute,
// followed by the browser and its arguments.
func appLaunchArgs(fs *flag.FlagSet, o *launchOpts) ([]string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	abs := func(p string) string {
		if p == "-" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(wd, p)
	}
	var args []string
	fs.Visit(func(f *flag.Flag) {
		value := f.Value.String()
		switch f.Name {
		case "dir", "name":
			return
		case "profile":
			value = abs(o.profile)
		case "socket":
			value = abs(o.socket)
		case "log":
			value = abs(o.logPath)
		}
		args = append(args, "-"+f.Name+"="+value)
	})
	b := fs.Arg(0)
	if strings.Contains(b, "/") {
		b = abs(o.browser.App)
	}
	return append(append(args, b), o.browserArgs...), nil
}
