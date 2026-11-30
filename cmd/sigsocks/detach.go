package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// readyEnv names the file descriptor a background copy reports its startup
// result on.
const readyEnv = "SIGSOCKS_READY_FD"

// detachWait is how long the terminal waits for the background copy to start.
const detachWait = 20 * time.Second

// detach reruns sigsocks with args in a new session and returns the exit status
// for the startup result it reports.
func detach(args []string, name, logPath string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitError
	}
	r, w, err := os.Pipe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sigsocks:", err)
		return exitError
	}
	defer r.Close()

	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), readyEnv+"=3") // ExtraFiles[0] is fd 3
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		w.Close()
		fmt.Fprintln(os.Stderr, "sigsocks: starting in the background:", err)
		return exitError
	}
	w.Close()

	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(r).ReadString('\n')
		line <- s
	}()
	select {
	case s := <-line:
		status, msg, ok := parseReport(s)
		if !ok {
			err := cmd.Wait()
			fmt.Fprintf(os.Stderr, "sigsocks: the background process exited while starting (%s); see %s\n", exitDescription(err), logPath)
			return exitError
		}
		if status != 0 {
			cmd.Wait()
			fmt.Fprintln(os.Stderr, "sigsocks:", msg)
			return status
		}
		cmd.Process.Release()
		fmt.Println("sigsocks:", msg)
		return 0
	case <-time.After(detachWait):
		cmd.Process.Release()
		fmt.Fprintf(os.Stderr, "sigsocks: %s is still starting in the background; see %s\n", name, logPath)
		return 0
	}
}

func parseReport(s string) (status int, msg string, ok bool) {
	code, msg, found := strings.Cut(strings.TrimSuffix(s, "\n"), " ")
	if !found {
		return 0, "", false
	}
	status, err := strconv.Atoi(code)
	return status, msg, err == nil
}

// readyPipe is the background copy's end of the startup report; a nil
// *readyPipe ignores reports.
type readyPipe struct{ f *os.File }

// takeReadyPipe returns the report pipe if this process is a background copy.
func takeReadyPipe() *readyPipe {
	v := os.Getenv(readyEnv)
	if v == "" {
		return nil
	}
	os.Unsetenv(readyEnv)
	fd, err := strconv.Atoi(v)
	if err != nil {
		return nil
	}
	syscall.CloseOnExec(fd)
	return &readyPipe{os.NewFile(uintptr(fd), "ready")}
}

// report sends the startup result once and closes the pipe.
func (p *readyPipe) report(status int, msg string) {
	if p == nil || p.f == nil {
		return
	}
	fmt.Fprintf(p.f, "%d %s\n", status, strings.ReplaceAll(msg, "\n", " "))
	p.f.Close()
	p.f = nil
}
