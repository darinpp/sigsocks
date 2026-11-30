// Package procwatch reports when processes of the same user exit, using kqueue.
package procwatch

import (
	"errors"
	"sync"
	"syscall"
	"time"
)

// Watcher counts live processes added to it.
type Watcher struct {
	kq      int
	changed chan struct{}
	done    chan struct{}
	stopped chan struct{}

	mu    sync.Mutex
	alive map[int]bool
}

// New starts a Watcher.
func New() (*Watcher, error) {
	kq, err := syscall.Kqueue()
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		kq:      kq,
		changed: make(chan struct{}, 1),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
		alive:   make(map[int]bool),
	}
	go w.run()
	return w, nil
}

// Add starts watching pid, doing nothing if it is already watched or has
// exited.
func (w *Watcher) Add(pid int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.alive[pid] {
		return nil
	}
	ev := syscall.Kevent_t{
		Ident:  uint64(pid),
		Filter: syscall.EVFILT_PROC,
		Flags:  syscall.EV_ADD | syscall.EV_ONESHOT,
		Fflags: syscall.NOTE_EXIT,
	}
	if _, err := syscall.Kevent(w.kq, []syscall.Kevent_t{ev}, nil, nil); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil // already gone
		}
		return err
	}
	w.alive[pid] = true
	w.notify()
	return nil
}

// Count returns how many watched processes are still running.
func (w *Watcher) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.alive)
}

// Changed receives a value after processes are added or exit, possibly once for
// several changes.
func (w *Watcher) Changed() <-chan struct{} { return w.changed }

// Close stops the watcher.
func (w *Watcher) Close() {
	select {
	case <-w.done:
		return
	default:
	}
	close(w.done)
	<-w.stopped
	syscall.Close(w.kq)
}

func (w *Watcher) notify() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *Watcher) run() {
	defer close(w.stopped)
	events := make([]syscall.Kevent_t, 16)
	timeout := syscall.NsecToTimespec(int64(250 * time.Millisecond))
	for {
		select {
		case <-w.done:
			return
		default:
		}
		n, err := syscall.Kevent(w.kq, nil, events, &timeout)
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}
		w.removeExited(events[:n])
		w.notify()
	}
}

func (w *Watcher) removeExited(events []syscall.Kevent_t) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, ev := range events {
		if ev.Filter == syscall.EVFILT_PROC && ev.Fflags&syscall.NOTE_EXIT != 0 {
			delete(w.alive, int(ev.Ident))
		}
	}
}
