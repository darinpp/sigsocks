package procwatch

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newWatcher(t *testing.T) *Watcher {
	t.Helper()
	w, err := New()
	require.NoError(t, err)
	t.Cleanup(w.Close)
	return w
}

// waitCount waits for the watcher to report n live processes.
func waitCount(t *testing.T, w *Watcher, n int, within time.Duration) {
	t.Helper()
	deadline := time.After(within)
	for w.Count() != n {
		select {
		case <-w.Changed():
		case <-deadline:
			require.Equal(t, n, w.Count())
		}
	}
}

func TestReportsChildExit(t *testing.T) {
	w := newWatcher(t)
	cmd := exec.Command("/bin/sleep", "0.3")
	require.NoError(t, cmd.Start())
	defer cmd.Wait()
	require.NoError(t, w.Add(cmd.Process.Pid))
	// Adding the same process twice is fine.
	require.NoError(t, w.Add(cmd.Process.Pid))
	require.Equal(t, 1, w.Count())
	waitCount(t, w, 0, 5*time.Second)
}

// The watcher sees the exit of a process that isn't its child.
func TestReportsExitOfNonChild(t *testing.T) {
	w := newWatcher(t)
	out, err := exec.Command("/bin/sh", "-c", "/bin/sleep 0.5 >/dev/null 2>&1 & echo $!").Output()
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	require.NoError(t, err)
	require.NoError(t, w.Add(pid))
	// The orphaned sleep is still running.
	require.Equal(t, 1, w.Count())
	waitCount(t, w, 0, 5*time.Second)
}

func TestIgnoresExitedProcess(t *testing.T) {
	w := newWatcher(t)
	cmd := exec.Command("/usr/bin/true")
	require.NoError(t, cmd.Run())
	require.NoError(t, w.Add(cmd.Process.Pid))
	require.Equal(t, 0, w.Count())
}
