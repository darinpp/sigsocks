// Package appbundle writes a small macOS app that runs a command when opened.
package appbundle

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// IDPrefix starts the bundle identifier of every app Write makes.
const IDPrefix = "io.github.darinpp.sigsocks.launcher."

// executable is the name of the script inside every app Write makes.
const executable = "sigsocks-launcher"

// Spec describes an app.
type Spec struct {
	Name    string   // shown in Finder, e.g. "Firefox via sigsocks"
	Icon    string   // .icns file copied into the app
	Command []string // absolute program path and its arguments
}

// Write makes the app at path, replacing an app Write made there earlier.
func Write(path string, s Spec) error {
	if err := checkReplaceable(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".sigsocks-app-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	app := filepath.Join(tmp, filepath.Base(path))
	if err := build(app, s); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return os.Rename(app, path)
}

// checkReplaceable fails if something other than an app from Write is at path.
func checkReplaceable(path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(path, "Contents", "MacOS", executable)); err != nil {
		return fmt.Errorf("%s already exists and isn't a sigsocks app", path)
	}
	return nil
}

func build(app string, s Spec) error {
	macOS := filepath.Join(app, "Contents", "MacOS")
	resources := filepath.Join(app, "Contents", "Resources")
	for _, dir := range []string{macOS, resources} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := copyFile(s.Icon, filepath.Join(resources, "AppIcon.icns")); err != nil {
		return fmt.Errorf("copying the icon: %w", err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(infoPlist(s)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(macOS, executable), []byte(script(s)), 0o755)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func infoPlist(s Spec) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	for _, kv := range [][2]string{
		{"CFBundleExecutable", executable},
		{"CFBundleIconFile", "AppIcon"},
		{"CFBundleIdentifier", IDPrefix + idSuffix(s.Name)},
		{"CFBundleInfoDictionaryVersion", "6.0"},
		{"CFBundleName", s.Name},
		{"CFBundlePackageType", "APPL"},
	} {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", kv[0], xmlText(kv[1]))
	}
	b.WriteString("\t<key>LSUIElement</key>\n\t<true/>\n</dict>\n</plist>\n")
	return b.String()
}

func xmlText(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// idSuffix turns an app name into bundle identifier characters, e.g.
// "Firefox via sigsocks" into "firefox-via-sigsocks".
func idSuffix(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return b.String()
}

// script runs the command and shows its output in an alert if it fails.
func script(s Spec) string {
	quoted := make([]string, len(s.Command))
	for i, arg := range s.Command {
		quoted[i] = shellQuote(arg)
	}
	return fmt.Sprintf(`#!/bin/sh
out=$(%s 2>&1) && exit 0
/usr/bin/osascript -e 'on run argv' -e 'display alert (item 1 of argv) message (item 2 of argv) as critical' -e 'end run' %s "$out"
exit 1
`, strings.Join(quoted, " "), shellQuote(s.Name))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
