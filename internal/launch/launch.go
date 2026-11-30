// Package launch decides when a launched browser session is over.
package launch

import (
	"context"
	"time"

	"github.com/darinpp/sigsocks/internal/procwatch"
)

// DefaultLinger is how long the proxy stays up after the last browser process
// exits.
const DefaultLinger = 5 * time.Second

// Wait blocks until childExited is closed and no process tracked by w has run
// for linger, or until ctx ends.
func Wait(ctx context.Context,
	childExited <-chan struct{}, w *procwatch.Watcher, linger time.Duration,
	logf func(string, ...any),
) {
	exited := false
	var idle *time.Timer
	var idleC <-chan time.Time
	defer func() {
		if idle != nil {
			idle.Stop()
		}
	}()
	for {
		switch none := w.Count() == 0; {
		case exited && none && idle == nil:
			idle = time.NewTimer(linger)
			idleC = idle.C
			logf("no browser process left; stopping in %v unless one connects", linger)
		case !none && idle != nil:
			idle.Stop()
			idle, idleC = nil, nil
			logf("a browser process connected; staying up")
		}

		select {
		case <-ctx.Done():
			return
		case <-childExited:
			exited = true
			childExited = nil
		case <-w.Changed():
		case <-idleC:
			if w.Count() == 0 {
				return
			}
			idle, idleC = nil, nil
		}
	}
}
