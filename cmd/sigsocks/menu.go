package main

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/darinpp/sigsocks/internal/menubar"
)

// newMenu puts sigsocks in the menu bar. It must be called from the main
// goroutine.
func newMenu(s *session) (*menubar.Menu, error) {
	o, logger := s.o, s.logger
	items := []menubar.Item{
		{Title: "New " + o.browser.Name + " Window", Action: func() {
			msg, err := s.newWindow()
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
		menubar.Item{Title: "Quit " + o.browser.Name + " and sigsocks", Action: func() {
			// The same as Ctrl-C or kill: asks the browser to quit if it
			// runs, then stops the proxy.
			syscall.Kill(os.Getpid(), syscall.SIGTERM)
		}},
	)
	return menubar.New(menubar.Config{Title: o.browser.Name + " via sigsocks", Items: items})
}
