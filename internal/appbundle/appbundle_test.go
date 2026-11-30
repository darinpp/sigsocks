package appbundle

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func icon(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "browser.icns")
	require.NoError(t, os.WriteFile(path, []byte("icon bytes"), 0o644))
	return path
}

func plistValue(t *testing.T, app, key string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-",
		filepath.Join(app, "Contents", "Info.plist")).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func TestWriteMakesApp(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Apps", "Fire & Fox.app")
	require.NoError(t, Write(app, Spec{Name: "Fire & Fox", Icon: icon(t), Command: []string{"/bin/true"}}))

	require.NoError(t, exec.Command("/usr/bin/plutil", "-lint", filepath.Join(app, "Contents", "Info.plist")).Run())
	require.Equal(t, "Fire & Fox", plistValue(t, app, "CFBundleName"))
	require.Equal(t, IDPrefix+"fire-fox", plistValue(t, app, "CFBundleIdentifier"))
	require.Equal(t, "true", plistValue(t, app, "LSUIElement"))

	got, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "AppIcon.icns"))
	require.NoError(t, err)
	require.Equal(t, "icon bytes", string(got))

	fi, err := os.Stat(filepath.Join(app, "Contents", "MacOS", plistValue(t, app, "CFBundleExecutable")))
	require.NoError(t, err)
	require.NotZero(t, fi.Mode().Perm()&0o100)
}

func TestWriteReplacesItsOwnApp(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Launcher.app")
	require.NoError(t, Write(app, Spec{Name: "First", Icon: icon(t), Command: []string{"/bin/true"}}))
	require.NoError(t, Write(app, Spec{Name: "Second", Icon: icon(t), Command: []string{"/bin/true"}}))
	require.Equal(t, "Second", plistValue(t, app, "CFBundleName"))

	// No temporary folder is left behind.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestWriteKeepsOtherApp(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Firefox.app")
	mine := filepath.Join(app, "Contents", "Info.plist")
	require.NoError(t, os.MkdirAll(filepath.Dir(mine), 0o755))
	require.NoError(t, os.WriteFile(mine, []byte("not ours"), 0o644))

	err := Write(app, Spec{Name: "Firefox", Icon: icon(t), Command: []string{"/bin/true"}})
	require.ErrorContains(t, err, "isn't a sigsocks app")
	got, err := os.ReadFile(mine)
	require.NoError(t, err)
	require.Equal(t, "not ours", string(got))
}

func TestScriptPassesArgumentsUnchanged(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Echo.app")
	args := []string{"a b", "it's", "$HOME", `"q"`, "`x`"}
	command := append([]string{"/bin/sh", "-c", `printf '%s\n' "$@" > "$OUT"`, "sh"}, args...)
	require.NoError(t, Write(app, Spec{Name: "Echo", Icon: icon(t), Command: command}))

	out := filepath.Join(t.TempDir(), "args")
	cmd := exec.Command(filepath.Join(app, "Contents", "MacOS", executable))
	cmd.Env = append(os.Environ(), "OUT="+out)
	require.NoError(t, cmd.Run())
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Equal(t, strings.Join(args, "\n")+"\n", string(got))
}

func TestIDSuffix(t *testing.T) {
	for in, want := range map[string]string{
		"Firefox via sigsocks": "firefox-via-sigsocks",
		"  LibreWolf (work) ":  "librewolf-work",
		"Ünïcode":              "n-code",
		"!!!":                  "app",
	} {
		require.Equal(t, want, idSuffix(in))
	}
}
