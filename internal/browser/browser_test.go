package browser

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLookup(t *testing.T) {
	b, err := Lookup("LibreWolf")
	require.NoError(t, err)
	require.Equal(t, "/Applications/LibreWolf.app/Contents/MacOS/librewolf", b.ExecutablePath())
	require.Contains(t, b.Requirement, `identifier "net.librewolf.librewolf"`)
	require.Contains(t, b.Requirement, `certificate leaf[subject.OU] = "2S5C46ZFKS"`)

	// An unknown name is refused with the list of presets.
	_, err = Lookup("chrome")
	require.ErrorContains(t, err, "firefox, librewolf")
}

// fakeApp makes an app bundle that holds only an Info.plist.
func fakeApp(t *testing.T, identifier, executable string) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Some Browser.app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents"), 0o755))
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>` + identifier + `</string>
<key>CFBundleExecutable</key><string>` + executable + `</string>
<key>CFBundleIconFile</key><string>browser</string>
</dict></plist>`
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644))
	return app
}

func TestResolveAppPath(t *testing.T) {
	app := fakeApp(t, "net.librewolf.librewolf", "librewolf")
	b, err := Resolve(app)
	require.NoError(t, err)
	want, err := Lookup("librewolf")
	require.NoError(t, err)
	require.Equal(t, "librewolf", b.Name)
	require.Equal(t, want.Requirement, b.Requirement)
	require.Equal(t, filepath.Join(app, "Contents/MacOS/librewolf"), b.ExecutablePath())
}

func TestIconPath(t *testing.T) {
	app := fakeApp(t, "org.mozilla.firefox", "firefox")
	b, err := Resolve(app)
	require.NoError(t, err)
	icon, err := b.IconPath()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(app, "Contents/Resources/browser.icns"), icon)
}

func TestResolveUnknownApp(t *testing.T) {
	_, err := Resolve(fakeApp(t, "com.example.browser", "browser"))
	require.ErrorContains(t, err, `"com.example.browser"`)
	_, err = Resolve(filepath.Join(t.TempDir(), "Missing.app"))
	require.Error(t, err)
}

func TestResolveName(t *testing.T) {
	b, err := Resolve("firefox")
	require.NoError(t, err)
	require.Equal(t, "/Applications/Firefox.app", b.App)
}
