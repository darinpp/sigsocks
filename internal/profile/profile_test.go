package profile

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

const sock = "/Users/someone/.local/state/sigsocks/firefox.sock"

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestPrepareNewProfile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "firefox-profile")
	require.NoError(t, Prepare(dir, sock))
	fi, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	path := filepath.Join(dir, "user.js")
	fi, err = os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	got := read(t, path)
	for _, want := range []string{
		`user_pref("network.proxy.socks", "file:///Users/someone/.local/state/sigsocks/firefox.sock");`,
		`user_pref("network.proxy.type", 1);`,
		`user_pref("network.proxy.failover_direct", false);`,
		`user_pref("network.http.http3.enable", false);`,
	} {
		require.Contains(t, got, want)
	}
}

func TestPrepareKeepsUserPrefsAndReplacesBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user.js")
	mine := `user_pref("browser.startup.homepage", "about:blank");`
	require.NoError(t, os.WriteFile(path, []byte(mine+"\n"), 0o644))
	require.NoError(t, Prepare(dir, "/old.sock"))
	// A pref added after the block by hand must survive too.
	after := `user_pref("general.smoothScroll", false);`
	require.NoError(t, os.WriteFile(path, []byte(read(t, path)+after+"\n"), 0o600))
	require.NoError(t, Prepare(dir, sock))
	got := read(t, path)
	require.Equal(t, 1, strings.Count(got, "BEGIN sigsocks"))
	require.Equal(t, 1, strings.Count(got, endMarker))
	require.NotContains(t, got, "/old.sock")
	require.Contains(t, got, mine)
	require.Contains(t, got, after)
	// The managed block is last.
	require.True(t, strings.HasSuffix(got, endMarker+"\n"))

	// Running again changes nothing.
	require.NoError(t, Prepare(dir, sock))
	require.Equal(t, got, read(t, path))
}

func TestPrepared(t *testing.T) {
	dir := t.TempDir()
	ok, err := Prepared(dir, sock)
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, Prepare(dir, sock))
	ok, err = Prepared(dir, sock)
	require.NoError(t, err)
	require.True(t, ok)

	// A block for another socket doesn't count.
	ok, err = Prepared(dir, "/other.sock")
	require.NoError(t, err)
	require.False(t, ok)

	// Neither does a block followed by prefs added by hand.
	path := filepath.Join(dir, "user.js")
	require.NoError(t, os.WriteFile(path, []byte(read(t, path)+`user_pref("network.proxy.type", 0);`+"\n"), 0o600))
	ok, err = Prepared(dir, sock)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestSocketName(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/a/Library/Application Support/sigsocks/librewolf-profile": "librewolf.sock",
		"/Users/a/work ff":  "work_ff.sock",
		"/Users/a/-profile": "profile.sock",
		"/x/..":             "profile.sock",
	} {
		require.Equal(t, want, SocketName(in))
	}
}

// TestHoldParentLock is the helper process of TestInUse: it locks the file
// named by the environment, as a browser does, and keeps it until stdin closes.
func TestHoldParentLock(t *testing.T) {
	path := os.Getenv("SIGSOCKS_HOLD_LOCK")
	if path == "" {
		t.Skip("helper process")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	lk := syscall.Flock_t{Type: syscall.F_WRLCK}
	require.NoError(t, syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lk))
	os.Stdout.WriteString("locked\n")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func TestInUse(t *testing.T) {
	dir := t.TempDir()
	require.False(t, InUse(dir), "no lock file")

	lock := filepath.Join(dir, ".parentlock")
	require.NoError(t, os.WriteFile(lock, nil, 0o644))
	require.False(t, InUse(dir), "lock file nobody holds")

	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldParentLock$")
	cmd.Env = append(os.Environ(), "SIGSOCKS_HOLD_LOCK="+lock)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked\n", line)
	require.True(t, InUse(dir), "lock held by another process")

	in.Close()
	require.NoError(t, cmd.Wait())
	require.False(t, InUse(dir), "the kernel drops the lock when the holder exits")
}
