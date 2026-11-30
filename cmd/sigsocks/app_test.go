package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// home is a fake home folder, short enough for the default socket path.
const home = "/nonexistent-home"

// fakeFirefox makes an app bundle in dir that resolves to the firefox preset.
func fakeFirefox(t *testing.T, dir string) string {
	t.Helper()
	app := filepath.Join(dir, "My Firefox.app")
	for _, d := range []string{"MacOS", "Resources"} {
		require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", d), 0o755))
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>org.mozilla.firefox</string>
<key>CFBundleExecutable</key><string>firefox</string>
<key>CFBundleIconFile</key><string>firefox.icns</string>
</dict></plist>`
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "MacOS", "firefox"), nil, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Resources", "firefox.icns"), []byte("icon"), 0o644))
	return app
}

func TestAppLaunchArgs(t *testing.T) {
	t.Chdir(t.TempDir())
	fakeFirefox(t, ".")
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.String("dir", "", "")
	fs.String("name", "", "")
	lf := addLaunchFlags(fs, home)
	require.NoError(t, fs.Parse([]string{
		"-dir", "apps", "-name", "N", "-dns", "dhcp", "-v",
		"-profile", "rel/p", "-log", "~/l.log",
		"./My Firefox.app", "https://example.com",
	}))
	o, _, ok := lf.opts(home, fs.Args())
	require.True(t, ok)

	args, err := appLaunchArgs(fs, o)
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, []string{
		"-dns=dhcp",
		"-log=" + filepath.Join(home, "l.log"),
		"-profile=" + filepath.Join(wd, "rel/p"),
		"-v=true",
		filepath.Join(wd, "My Firefox.app"),
		"https://example.com",
	}, args)
}

func TestAppWritesLauncher(t *testing.T) {
	dir := t.TempDir()
	app := fakeFirefox(t, dir)
	require.Equal(t, 0, runApp(home, []string{"-dir", dir, "-dns", "dhcp", app}))

	scripts, err := filepath.Glob(filepath.Join(dir, "My Firefox via sigsocks.app", "Contents", "MacOS", "*"))
	require.NoError(t, err)
	require.Len(t, scripts, 1)
	script, err := os.ReadFile(scripts[0])
	require.NoError(t, err)
	exe, err := os.Executable()
	require.NoError(t, err)
	require.Contains(t, string(script), "'"+exe+"' 'launch' '-dns=dhcp' '"+app+"'")
}

func TestAppRefusesForeground(t *testing.T) {
	dir := t.TempDir()
	require.Equal(t, exitUsage, runApp(home, []string{"-dir", dir, "-f", fakeFirefox(t, dir)}))
	_, err := os.Stat(filepath.Join(dir, "My Firefox via sigsocks.app"))
	require.True(t, os.IsNotExist(err))
}
