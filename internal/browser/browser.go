// Package browser holds presets for the Gecko-based browsers sigsocks can
// verify and launch.
package browser

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Browser describes a browser the proxy may accept and the launcher may start.
type Browser struct {
	Name        string // preset key, e.g. "librewolf"
	Identifier  string // bundle and code-signing identifier, e.g. "net.librewolf.librewolf"
	App         string // app bundle path
	Executable  string // binary inside the app bundle
	Requirement string // code requirement the browser's processes must satisfy
}

// ExecutablePath is the absolute path of the browser binary.
func (b Browser) ExecutablePath() string { return filepath.Join(b.App, b.Executable) }

// IconPath is the path of the app's .icns icon.
func (b Browser) IconPath() (string, error) {
	name, err := plistString(filepath.Join(b.App, "Contents", "Info.plist"), "CFBundleIconFile")
	if err != nil {
		return "", err
	}
	if filepath.Ext(name) == "" {
		name += ".icns"
	}
	return filepath.Join(b.App, "Contents", "Resources", name), nil
}

// developerID is the part of a designated requirement that every Developer ID
// signed app shares.
const developerID = `anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] /* exists */ and certificate leaf[field.1.2.840.113635.100.6.1.13] /* exists */`

// DeveloperIDRequirement builds the requirement for a Developer ID signed app
// with the given code-signing identifier and Team ID.
func DeveloperIDRequirement(identifier, teamID string) string {
	return fmt.Sprintf(`identifier %q and %s and certificate leaf[subject.OU] = %q`, identifier, developerID, teamID)
}

func preset(name, identifier, teamID, app, executable string) Browser {
	return Browser{
		Name:        name,
		Identifier:  identifier,
		App:         app,
		Executable:  executable,
		Requirement: DeveloperIDRequirement(identifier, teamID),
	}
}

var presets = map[string]Browser{
	// Team 43AQ936H96 is Mozilla Corporation.
	"firefox": preset("firefox", "org.mozilla.firefox", "43AQ936H96", "/Applications/Firefox.app", "Contents/MacOS/firefox"),
	// Team 2S5C46ZFKS is Calibour Limited.
	"librewolf": preset("librewolf", "net.librewolf.librewolf", "2S5C46ZFKS", "/Applications/LibreWolf.app", "Contents/MacOS/librewolf"),
}

// Names lists the preset names in order.
func Names() []string {
	names := make([]string, 0, len(presets))
	for n := range presets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Lookup returns the preset called name (case-insensitive).
func Lookup(name string) (Browser, error) {
	b, ok := presets[strings.ToLower(name)]
	if !ok {
		return Browser{}, fmt.Errorf("unknown browser %q (known: %s; or give a custom requirement)", name, strings.Join(Names(), ", "))
	}
	return b, nil
}

// Resolve returns the preset for a name, or for an app bundle path the preset
// matching its bundle identifier, with the app's own path and executable.
func Resolve(nameOrApp string) (Browser, error) {
	if !strings.Contains(nameOrApp, "/") {
		return Lookup(nameOrApp)
	}
	app := filepath.Clean(nameOrApp)
	plist := filepath.Join(app, "Contents", "Info.plist")
	id, err := plistString(plist, "CFBundleIdentifier")
	if err != nil {
		return Browser{}, err
	}
	exe, err := plistString(plist, "CFBundleExecutable")
	if err != nil {
		return Browser{}, err
	}
	for _, b := range presets {
		if b.Identifier == id {
			b.App = app
			b.Executable = filepath.Join("Contents", "MacOS", exe)
			return b, nil
		}
	}
	return Browser{}, fmt.Errorf("%s has bundle identifier %q, which matches no preset (known: %s; or give a custom requirement)",
		app, id, strings.Join(Names(), ", "))
}

// plistString reads one string key from a property list, XML or binary.
func plistString(plist, key string) (string, error) {
	out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist).Output()
	if err != nil {
		return "", fmt.Errorf("reading %s from %s: %w", key, plist, err)
	}
	return strings.TrimSpace(string(out)), nil
}
