package main

import (
	"log"
	"os"
	"os/exec"
	"syscall"

	"github.com/darinpp/sigsocks/internal/menubar"
)

// newMenu puts sigsocks in the menu bar. It must be called from the main
// goroutine.
func newMenu(o *launchOpts, logger *log.Logger) (*menubar.Menu, error) {
	items := []menubar.Item{
		{Title: "New Window", Action: func() {
			msg, err := openInRunning(o, handoffWait)
			if err != nil {
				msg = err.Error()
			}
			logger.Print("menu: ", msg)
		}},
	}
	if o.logPath != "-" {
		items = append(items, menubar.Item{Title: "Show Log", Action: func() {
			if err := exec.Command("open", o.logPath).Run(); err != nil {
				logger.Printf("menu: opening the log: %v", err)
			}
		}})
	}
	items = append(items,
		menubar.Item{},
		menubar.Item{Title: "Quit " + o.browser.Name, Action: func() {
			// The same as Ctrl-C or kill: asks the browser to quit, then
			// stops the proxy.
			syscall.Kill(os.Getpid(), syscall.SIGTERM)
		}},
	)
	return menubar.New(menubar.Config{Title: o.browser.Name + " via sigsocks", Items: items})
}
