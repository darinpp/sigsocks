package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/darinpp/sigsocks/internal/browser"
	"github.com/darinpp/sigsocks/internal/profile"
	"github.com/stretchr/testify/require"
)

// fakeBrowser returns launch options whose browser is a shell script running
// body, with a profile prepared for the options' socket.
func fakeBrowser(t *testing.T, body string) *launchOpts {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "browser"), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	o := &launchOpts{
		browser:     browser.Browser{Name: "fake", App: dir, Executable: "browser"},
		browserArgs: []string{"https://example.com"},
		profile:     filepath.Join(dir, "profile"),
		socket:      filepath.Join(dir, "fake.sock"),
	}
	require.NoError(t, profile.Prepare(o.profile, o.socket))
	setProfileInUse(t, true)
	return o
}

// setProfileInUse makes the test's browser profile look open, or not.
func setProfileInUse(t *testing.T, inUse bool) {
	t.Helper()
	was := profileInUse
	profileInUse = func(string) bool { return inUse }
	t.Cleanup(func() { profileInUse = was })
}

const recordArgs = `printf '%s\n' "$@" > "$(dirname "$0")/args"`

func TestOpenInRunningPassesArguments(t *testing.T) {
	o := fakeBrowser(t, recordArgs)
	msg, err := openInRunning(o, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, msg, "opened a new window")
	got, err := os.ReadFile(filepath.Join(o.browser.App, "args"))
	require.NoError(t, err)
	require.Equal(t, "-profile\n"+o.profile+"\nhttps://example.com\n", string(got))
}

func TestOpenInRunningReportsFailure(t *testing.T) {
	_, err := openInRunning(fakeBrowser(t, "exit 7"), 5*time.Second)
	require.ErrorContains(t, err, "status 7")
}

func TestOpenInRunningLeavesSlowBrowser(t *testing.T) {
	msg, err := openInRunning(fakeBrowser(t, "exec /bin/sleep 2"), 100*time.Millisecond)
	require.NoError(t, err)
	require.Contains(t, msg, "hasn't exited after 100ms")
}

func TestOpenInRunningNeedsPreparedProfile(t *testing.T) {
	o := fakeBrowser(t, recordArgs)
	require.NoError(t, profile.Prepare(o.profile, "/other.sock"))
	_, err := openInRunning(o, 5*time.Second)
	require.ErrorContains(t, err, "doesn't end with the block")
	// The browser never ran.
	_, err = os.Stat(filepath.Join(o.browser.App, "args"))
	require.True(t, os.IsNotExist(err))
}

func TestOpenInRunningStartsIsolatedBrowserWhenNoneRuns(t *testing.T) {
	o := fakeBrowser(t, recordArgs)
	setProfileInUse(t, false)
	msg, err := openInRunning(o, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, msg, "wasn't running")
	// Without -no-remote the browser could hand its window to another
	// browser, which doesn't use the proxy.
	require.Eventually(t, func() bool {
		got, err := os.ReadFile(filepath.Join(o.browser.App, "args"))
		return err == nil && string(got) == "-profile\n"+o.profile+"\n-no-remote\nhttps://example.com\n"
	}, 5*time.Second, 10*time.Millisecond)
}
