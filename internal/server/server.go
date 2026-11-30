// Package server owns the proxy's Unix socket and hands connections from peers
// that pass the code-signature check to a Handler.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/darinpp/sigsocks/internal/peer"
)

// MaxSocketPath is the longest socket path macOS accepts.
const MaxSocketPath = 103

// DefaultGraceTimeout is how long open connections may finish after shutdown
// starts.
const DefaultGraceTimeout = 5 * time.Second

// ErrAlreadyRunning means another instance holds the socket's lock.
var ErrAlreadyRunning = errors.New("another sigsocks instance owns this socket")

// Handler serves one accepted connection, whose ctx ends when the shutdown
// grace period runs out; the server closes conn after it returns.
type Handler func(ctx context.Context, conn *net.UnixConn, p peer.Result)

// Config configures a Server.
type Config struct {
	SocketPath   string
	Gate         *peer.Gate
	Handler      Handler       // nil closes accepted connections straight away
	Log          *log.Logger   // nil discards
	GraceTimeout time.Duration // 0 means DefaultGraceTimeout
	// Verbose logs every accepted connection, not just each process's first.
	Verbose bool
}

// Server is a listening proxy socket.
type Server struct {
	cfg  Config
	ln   *net.UnixListener
	lock *os.File

	wg    sync.WaitGroup
	mu    sync.Mutex
	conns map[*net.UnixConn]struct{}
}

// ValidateSocketPath checks that path is absolute, short enough for macOS,
// and uses only characters Firefox handles in a socket path.
func ValidateSocketPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("socket path %q must be absolute", path)
	}
	if len(path) > MaxSocketPath {
		return fmt.Errorf("socket path %q is %d bytes; macOS allows at most %d", path, len(path), MaxSocketPath)
	}
	for _, r := range path {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-", r)) {
			return fmt.Errorf("socket path %q contains %q; use only letters, digits and / . _ - (Firefox mishandles others, Mozilla bug 1308275)", path, r)
		}
	}
	return nil
}

// Listen claims the socket path and starts listening, returning
// ErrAlreadyRunning if a live instance owns it.
func Listen(cfg Config) (*Server, error) {
	if cfg.Gate == nil {
		return nil, errors.New("server: no peer gate configured")
	}
	if cfg.Log == nil {
		cfg.Log = log.New(io.Discard, "", 0)
	}
	if cfg.GraceTimeout == 0 {
		cfg.GraceTimeout = DefaultGraceTimeout
	}
	path := cfg.SocketPath
	if err := ValidateSocketPath(path); err != nil {
		return nil, err
	}
	if err := ensurePrivateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}

	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("locking %s.lock: %w", path, err)
	}

	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			lock.Close()
			return nil, fmt.Errorf("%s exists and is not a socket; not replacing it", path)
		}
		if err := os.Remove(path); err != nil {
			lock.Close()
			return nil, fmt.Errorf("removing stale socket: %w", err)
		}
		cfg.Log.Printf("removed stale socket %s", path)
	}

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		lock.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		lock.Close()
		return nil, err
	}
	return &Server{cfg: cfg, ln: ln, lock: lock, conns: make(map[*net.UnixConn]struct{})}, nil
}

// ensurePrivateDir creates dir with mode 0700, or checks that an existing dir
// is this user's and closed to others.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("socket folder %s belongs to uid %d, not you", dir, st.Uid)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("socket folder %s has mode %04o; other users could reach the socket. Use a private folder or run: chmod 700 %s", dir, perm, dir)
	}
	return nil
}

// Close stops listening, removes the socket and releases the lock, for when Run
// will not be called.
func (s *Server) Close() {
	s.ln.Close()
	os.Remove(s.cfg.SocketPath)
	s.lock.Close()
}

// Run accepts connections until ctx is cancelled, then shuts down, giving open
// connections the grace period to finish.
func (s *Server) Run(ctx context.Context) error {
	connCtx, cancelConns := context.WithCancel(context.Background())
	defer cancelConns()

	stop := context.AfterFunc(ctx, func() { s.ln.Close() })
	defer stop()

	var runErr error
	for {
		conn, err := s.ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if errors.Is(err, net.ErrClosed) {
				runErr = err
				break
			}
			s.cfg.Log.Printf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		s.track(conn)
		s.wg.Add(1)
		go s.serve(connCtx, conn)
	}

	s.ln.Close()
	if err := os.Remove(s.cfg.SocketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.cfg.Log.Printf("removing socket: %v", err)
	}
	s.lock.Close()

	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(s.cfg.GraceTimeout):
		n := s.closeConns()
		s.cfg.Log.Printf("grace period over; closed %d open connection(s)", n)
		cancelConns()
		<-done
	}
	return runErr
}

func (s *Server) track(conn *net.UnixConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns[conn] = struct{}{}
}

func (s *Server) untrack(conn *net.UnixConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, conn)
}

// closeConns closes every open connection and returns how many there were.
func (s *Server) closeConns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		c.Close()
	}
	return len(s.conns)
}

func (s *Server) serve(ctx context.Context, conn *net.UnixConn) {
	defer s.wg.Done()
	defer func() {
		conn.Close()
		s.untrack(conn)
	}()

	tok, err := peer.PeerToken(conn)
	if err != nil {
		s.cfg.Log.Printf("reject reason=%q", "reading peer token: "+err.Error())
		return
	}
	r, cached := s.cfg.Gate.Check(tok)
	if !r.Allowed {
		s.cfg.Log.Print(r)
		return
	}
	if s.cfg.Verbose || !cached {
		s.cfg.Log.Printf("%v cached=%v", r, cached)
	}
	if s.cfg.Handler != nil {
		s.cfg.Handler(ctx, conn, r)
	}
}
