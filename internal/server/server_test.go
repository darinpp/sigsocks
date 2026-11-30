package server

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/stretchr/testify/require"
)

type fakeChecker struct{ allow bool }

func (f fakeChecker) Check(tok peer.AuditToken) peer.Result {
	r := peer.Result{PID: tok.PID(), PIDVersion: tok.PIDVersion(), Allowed: f.allow}
	if f.allow {
		r.Rule = "fake"
	} else {
		r.Reason = "fake refusal"
	}
	return r
}

// syncBuffer is a log destination that is safe to read while the server writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// socketPath returns a path for the socket inside a not-yet-created folder
// "run", in a temp dir short enough for the 103-byte limit.
func socketPath(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "ss")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })
	p := filepath.Join(base, "run", "s.sock")
	if len(p) > MaxSocketPath {
		t.Skipf("temp dir too long for a socket path: %s", p)
	}
	return p
}

func config(t *testing.T, path string, allow bool) (Config, *syncBuffer) {
	logs := &syncBuffer{}
	return Config{
		SocketPath:   path,
		Gate:         peer.NewGate(fakeChecker{allow: allow}),
		Log:          log.New(logs, "", 0),
		GraceTimeout: 200 * time.Millisecond,
	}, logs
}

func listen(t *testing.T, cfg Config) *Server {
	t.Helper()
	s, err := Listen(cfg)
	require.NoError(t, err)
	return s
}

// start runs s until the test ends or the returned stop is called.
func start(t *testing.T, s *Server) (stop func() error) {
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- s.Run(ctx) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() { cancel(); err = <-errc })
		return err
	}
	t.Cleanup(func() { require.NoError(t, stop()) })
	return stop
}

func TestValidateSocketPath(t *testing.T) {
	require.NoError(t, ValidateSocketPath("/Users/someone/.local/state/sigsocks/socks.sock"))
	for _, bad := range []string{
		"relative/s.sock",
		"/Users/some one/s.sock",
		"/tmp/" + strings.Repeat("a", MaxSocketPath) + ".sock",
		"/tmp/s%20.sock",
	} {
		require.Error(t, ValidateSocketPath(bad))
	}
}

func TestListenCreatesPrivateSocket(t *testing.T) {
	path := socketPath(t)
	cfg, _ := config(t, path, true)
	s := listen(t, cfg)
	start(t, s)

	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dir.Mode().Perm())
	sock, err := os.Lstat(path)
	require.NoError(t, err)
	require.Equal(t, os.ModeSocket, sock.Mode().Type())
	require.Equal(t, os.FileMode(0o600), sock.Mode().Perm())
}

func TestRefusesSharedFolder(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.Chmod(filepath.Dir(path), 0o755))
	cfg, _ := config(t, path, true)
	_, err := Listen(cfg)
	require.ErrorContains(t, err, "chmod 700")
}

func TestSecondInstanceIsRefused(t *testing.T) {
	path := socketPath(t)
	cfg, _ := config(t, path, true)
	stop := start(t, listen(t, cfg))

	_, err := Listen(cfg)
	require.ErrorIs(t, err, ErrAlreadyRunning)
	// The first instance's socket must be untouched.
	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	c.Close()

	// After the first stops, a new instance can start.
	require.NoError(t, stop())
	start(t, listen(t, cfg))
}

func TestReplacesStaleSocket(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	// Leave a socket file behind with no process, as a crash would.
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	old.SetUnlinkOnClose(false)
	require.NoError(t, old.Close())

	cfg, logs := config(t, path, true)
	start(t, listen(t, cfg))
	require.Contains(t, logs.String(), "removed stale socket")
	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	c.Close()
}

func TestDoesNotReplaceNonSocket(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("keep me"), 0o600))
	cfg, _ := config(t, path, true)
	_, err := Listen(cfg)
	require.Error(t, err)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(b))
}

func TestAcceptedPeerReachesHandler(t *testing.T) {
	path := socketPath(t)
	cfg, logs := config(t, path, true)
	got := make(chan peer.Result, 1)
	cfg.Handler = func(_ context.Context, conn *net.UnixConn, p peer.Result) {
		conn.Write([]byte("hi"))
		got <- p
	}
	start(t, listen(t, cfg))

	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer c.Close()
	buf := make([]byte, 2)
	_, err = io.ReadFull(c, buf)
	require.NoError(t, err)
	require.Equal(t, "hi", string(buf))
	p := <-got
	require.Equal(t, os.Getpid(), p.PID)
	require.Equal(t, "fake", p.Rule)
	require.Contains(t, logs.String(), "accept rule=fake")
}

func TestRejectedPeerIsClosed(t *testing.T) {
	path := socketPath(t)
	cfg, logs := config(t, path, false)
	var handled atomic.Bool
	cfg.Handler = func(context.Context, *net.UnixConn, peer.Result) { handled.Store(true) }
	start(t, listen(t, cfg))

	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = c.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
	require.False(t, handled.Load())
	require.Contains(t, logs.String(), `reject reason="fake refusal"`)
}

func TestShutdownRemovesSocketAndClosesSlowConnections(t *testing.T) {
	path := socketPath(t)
	cfg, logs := config(t, path, true)
	handlerDone := make(chan struct{})
	cfg.Handler = func(ctx context.Context, conn *net.UnixConn, _ peer.Result) {
		defer close(handlerDone)
		<-ctx.Done() // never finishes on its own
	}
	stop := start(t, listen(t, cfg))

	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer c.Close()
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "accept") },
		5*time.Second, 10*time.Millisecond)

	began := time.Now()
	require.NoError(t, stop())
	took := time.Since(began)
	require.GreaterOrEqual(t, took, cfg.GraceTimeout)
	require.LessOrEqual(t, took, cfg.GraceTimeout+2*time.Second)
	<-handlerDone
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Contains(t, logs.String(), "closed 1 open connection")
}
