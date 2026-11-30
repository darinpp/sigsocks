package peer_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/darinpp/sigsocks/internal/browser"
	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/stretchr/testify/require"
)

// listen opens a Unix socket in a fresh directory, under /tmp when the test
// temp dir is too long for a socket path.
func listen(t *testing.T) (*net.UnixListener, string) {
	t.Helper()
	dir := t.TempDir()
	if len(dir) > 80 {
		var err error
		dir, err = os.MkdirTemp("/tmp", "ss")
		require.NoError(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	path := filepath.Join(dir, "s.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	return ln, path
}

// accept waits for one connection, keeps it open until the test ends, and
// returns its peer's audit token.
func accept(t *testing.T, ln *net.UnixListener) peer.AuditToken {
	t.Helper()
	require.NoError(t, ln.SetDeadline(time.Now().Add(10*time.Second)))
	conn, err := ln.AcceptUnix()
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	tok, err := peer.PeerToken(conn)
	require.NoError(t, err)
	return tok
}

func presetRules(t *testing.T) []peer.Rule {
	t.Helper()
	var rules []peer.Rule
	for _, name := range browser.Names() {
		b, err := browser.Lookup(name)
		require.NoError(t, err)
		rules = append(rules, peer.Rule{Name: b.Name, Requirement: b.Requirement})
	}
	return rules
}

func checker(t *testing.T, rules ...peer.Rule) *peer.SecChecker {
	t.Helper()
	c, err := peer.NewSecChecker(rules)
	require.NoError(t, err)
	t.Cleanup(c.Close)
	return c
}

// selfToken connects to a socket from this test process.
func selfToken(t *testing.T) peer.AuditToken {
	t.Helper()
	ln, path := listen(t)
	c, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer c.Close()
	return accept(t, ln)
}

func TestPeerTokenNamesThisProcess(t *testing.T) {
	tok := selfToken(t)
	require.Equal(t, os.Getpid(), tok.PID())
	require.NotZero(t, tok.PIDVersion())
}

// The browser presets refuse the test binary, which the Go linker signs ad hoc.
func TestRejectsAdHocBinary(t *testing.T) {
	r := checker(t, presetRules(t)...).Check(selfToken(t))
	t.Log(r)
	require.False(t, r.Allowed)
	require.Empty(t, r.TeamID)
	require.NotEmpty(t, r.Path)
	// The reason names each rule that refused it.
	require.Contains(t, r.Reason, "firefox:")
}

// The test binary passes its own designated requirement.
func TestAcceptsMatchingRequirement(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	out, err := exec.Command("codesign", "-d", "-r-", exe).CombinedOutput()
	require.NoError(t, err)
	designated := regexp.MustCompile(`designated => (.+)`)
	require.Regexp(t, designated, string(out))
	m := designated.FindSubmatch(out)
	rules := append(presetRules(t), peer.Rule{Name: "self", Requirement: string(m[1])})
	r := checker(t, rules...).Check(selfToken(t))
	t.Log(r)
	require.True(t, r.Allowed)
	require.Equal(t, "self", r.Rule)
}

// Apple-signed /usr/bin/nc is refused by the browser presets and accepted by a
// requirement it meets.
func TestChecksOtherProcess(t *testing.T) {
	ln, path := listen(t)
	nc := exec.Command("/usr/bin/nc", "-U", path)
	stdin, err := nc.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, nc.Start())
	t.Cleanup(func() { stdin.Close(); nc.Process.Kill(); nc.Wait() })

	tok := accept(t, ln)
	require.Equal(t, nc.Process.Pid, tok.PID())

	r := checker(t, presetRules(t)...).Check(tok)
	t.Log(r)
	require.False(t, r.Allowed)
	require.Equal(t, "com.apple.nc", r.Identifier)

	r = checker(t, peer.Rule{Name: "apple", Requirement: `anchor apple and identifier "com.apple.nc"`}).Check(tok)
	t.Log(r)
	require.True(t, r.Allowed)
}

func TestNewSecCheckerRejectsBadInput(t *testing.T) {
	_, err := peer.NewSecChecker(nil)
	require.Error(t, err)
	// A requirement that doesn't compile is reported with its rule's name.
	_, err = peer.NewSecChecker([]peer.Rule{{Name: "bad", Requirement: "identifier and and"}})
	require.ErrorContains(t, err, `"bad"`)
	t.Log(err)
}
