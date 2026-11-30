package peer_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/darinpp/sigsocks/internal/browser"
	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/stretchr/testify/require"
)

// TestRealBrowser runs the browser SIGSOCKS_BROWSER names (a preset or app
// path) headless with a throwaway profile and checks every process that
// connects.
func TestRealBrowser(t *testing.T) {
	choice := os.Getenv("SIGSOCKS_BROWSER")
	if choice == "" {
		t.Skip("set SIGSOCKS_BROWSER to a preset (" + strings.Join(browser.Names(), ", ") + ") or an app path to run")
	}
	b, err := browser.Resolve(choice)
	require.NoError(t, err)
	_, err = os.Stat(b.ExecutablePath())
	require.NoError(t, err)

	own := checker(t, peer.Rule{Name: b.Name, Requirement: b.Requirement})
	var others []peer.Rule
	for _, n := range browser.Names() {
		o, err := browser.Lookup(n)
		require.NoError(t, err)
		if o.Name != b.Name {
			others = append(others, peer.Rule{Name: o.Name, Requirement: o.Requirement})
		}
	}

	ln, sock := listen(t)
	profile := t.TempDir()
	prefs := fmt.Sprintf(`user_pref("network.proxy.type", 1);
user_pref("network.proxy.socks", "file://%s");
user_pref("network.proxy.socks_port", 0);
user_pref("network.proxy.socks_version", 5);
user_pref("network.proxy.socks_remote_dns", true);
user_pref("network.proxy.failover_direct", false);
user_pref("network.http.http3.enable", false);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
`, sock)
	require.NoError(t, os.WriteFile(filepath.Join(profile, "user.js"), []byte(prefs), 0o600))

	cmd := exec.Command(b.ExecutablePath(), "--headless", "-profile", profile, "-no-remote", "https://example.com/")
	cmd.Env = append(os.Environ(), "MOZ_CRASHREPORTER_DISABLE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
	})
	t.Logf("started %s pid=%d", b.ExecutablePath(), cmd.Process.Pid)

	// Check every connection that arrives within a few seconds of the first.
	deadline := time.Now().Add(60 * time.Second)
	var seen int
	for {
		require.NoError(t, ln.SetDeadline(deadline))
		conn, err := ln.AcceptUnix()
		if seen > 0 && isTimeout(err) {
			break
		}
		require.NoError(t, err)
		t.Cleanup(func() { conn.Close() })
		if seen == 0 {
			deadline = time.Now().Add(3 * time.Second)
		}
		seen++

		tok, err := peer.PeerToken(conn)
		require.NoError(t, err)
		start := time.Now()
		r := own.Check(tok)
		took := time.Since(start)
		t.Logf("conn %d: %v (check took %v)", seen, r, took)
		require.True(t, r.Allowed)
		require.True(t, strings.HasPrefix(r.Path, b.App))
		if len(others) > 0 {
			require.False(t, checker(t, others...).Check(tok).Allowed)
		}
	}
	t.Logf("%d connection(s) checked", seen)
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}
