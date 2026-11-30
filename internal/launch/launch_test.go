package launch

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/darinpp/sigsocks/internal/procwatch"
	"github.com/stretchr/testify/require"
)

func watcher(t *testing.T) *procwatch.Watcher {
	t.Helper()
	w, err := procwatch.New()
	require.NoError(t, err)
	t.Cleanup(w.Close)
	return w
}

// startSleeper starts "sleep d" and returns it with a channel closed when it exits.
func startSleeper(d string) (*exec.Cmd, <-chan struct{}, error) {
	cmd := exec.Command("/bin/sleep", d)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	return cmd, done, nil
}

// sleeper starts "sleep d" and returns its PID and a channel closed when it exits.
func sleeper(t *testing.T, d string) (int, <-chan struct{}) {
	t.Helper()
	cmd, done, err := startSleeper(d)
	require.NoError(t, err)
	t.Cleanup(func() { cmd.Process.Kill(); <-done })
	return cmd.Process.Pid, done
}

// waitFor runs Wait and returns how long it took.
func waitFor(t *testing.T, ctx context.Context,
	child <-chan struct{}, w *procwatch.Watcher, linger time.Duration,
) time.Duration {
	t.Helper()
	start := time.Now()
	finished := make(chan struct{})
	go func() { Wait(ctx, child, w, linger, t.Logf); close(finished) }()
	select {
	case <-finished:
		return time.Since(start)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "Wait did not return")
		return 0
	}
}

func TestStopsLingerAfterBrowserExits(t *testing.T) {
	w := watcher(t)
	pid, done := sleeper(t, "0.3")
	require.NoError(t, w.Add(pid))
	took := waitFor(t, context.Background(), done, w, 200*time.Millisecond)
	// 0.3 s browser + 0.2 s linger
	require.GreaterOrEqual(t, took, 500*time.Millisecond)
	require.LessOrEqual(t, took, 2*time.Second)
}

func TestStopsWhenBrowserNeverConnected(t *testing.T) {
	w := watcher(t)
	_, done := sleeper(t, "0.1")
	took := waitFor(t, context.Background(), done, w, 100*time.Millisecond)
	require.LessOrEqual(t, took, 2*time.Second)
}

// A browser that restarts itself: the launched process exits, a new one
// connects during the linger, and the session lasts until that one exits.
func TestFollowsRestartedBrowser(t *testing.T) {
	w := watcher(t)
	first, firstDone := sleeper(t, "0.2")
	require.NoError(t, w.Add(first))
	type restart struct {
		cmd  *exec.Cmd
		done <-chan struct{}
		err  error
	}
	restarted := make(chan restart, 1)
	go func() {
		<-firstDone
		time.Sleep(100 * time.Millisecond) // within the linger
		cmd, done, err := startSleeper("0.8")
		if err == nil {
			err = w.Add(cmd.Process.Pid)
		}
		restarted <- restart{cmd, done, err}
	}()
	took := waitFor(t, context.Background(), firstDone, w, 400*time.Millisecond)
	second := <-restarted
	if second.cmd != nil {
		t.Cleanup(func() { second.cmd.Process.Kill(); <-second.done })
	}
	require.NoError(t, second.err)
	// 0.2 s first + 0.1 s gap + 0.8 s second + 0.4 s linger
	require.GreaterOrEqual(t, took, 1400*time.Millisecond)
	require.LessOrEqual(t, took, 3*time.Second)
}

func TestStopsOnContext(t *testing.T) {
	w := watcher(t)
	pid, done := sleeper(t, "30")
	require.NoError(t, w.Add(pid))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	took := waitFor(t, ctx, done, w, time.Second)
	require.LessOrEqual(t, took, 2*time.Second)
}
