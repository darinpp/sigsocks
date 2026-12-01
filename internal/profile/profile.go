// Package profile keeps a managed block of proxy prefs in a browser profile's
// user.js.
package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	beginMarker = "// BEGIN sigsocks: managed block, rewritten at every launch. Put your own prefs outside it."
	endMarker   = "// END sigsocks"
)

type pref struct {
	name  string
	value any // bool, int or string
	why   string
}

// Prefs returns the prefs sigsocks sets for a profile that uses socket.
func Prefs(socket string) []pref {
	return []pref{
		{"network.proxy.type", 1, "manual proxy"},
		{"network.proxy.socks", "file://" + socket, "SOCKS over a Unix socket (Mozilla bug 1211567)"},
		{"network.proxy.socks_port", 0, "unused with a socket path"},
		{"network.proxy.socks_version", 5, ""},
		{"network.proxy.socks_remote_dns", true, "the proxy resolves names"},
		{"network.proxy.socks5_remote_dns", true, "same, newer name"},
		{"network.proxy.http", "", "no HTTP proxy, so all traffic uses SOCKS"},
		{"network.proxy.ssl", "", ""},
		{"network.proxy.share_proxy_settings", false, ""},
		{"network.proxy.failover_direct", false, "never go direct if the proxy is down"},
		{"network.http.http3.enable", false, "no QUIC/UDP"},
		{"media.peerconnection.enabled", false, "no WebRTC"},
		{"network.trr.mode", 5, "DNS over HTTPS off"},
		{"network.dns.disablePrefetch", true, "no local DNS prefetch"},
		{"network.dns.disablePrefetchFromHTTPS", true, ""},
		{"network.http.speculative-parallel-limit", 0, "no speculative connections"},
		{"network.predictor.enabled", false, "same, older versions"},
		{"browser.shell.checkDefaultBrowser", false, "don't ask to be the default browser"},
	}
}

func (p pref) line() string {
	var v string
	switch x := p.value.(type) {
	case bool:
		v = strconv.FormatBool(x)
	case int:
		v = strconv.Itoa(x)
	case string:
		v = strconv.Quote(x)
	default:
		panic(fmt.Sprintf("pref %s: unsupported type %T", p.name, p.value))
	}
	line := fmt.Sprintf("user_pref(%q, %s);", p.name, v)
	if p.why != "" {
		line += " // " + p.why
	}
	return line
}

// Block returns the managed block for socket, markers included.
func Block(socket string) string {
	var b strings.Builder
	b.WriteString(beginMarker + "\n")
	for _, p := range Prefs(socket) {
		b.WriteString(p.line() + "\n")
	}
	b.WriteString(endMarker + "\n")
	return b.String()
}

// Prepare creates the profile folder (mode 0700) if needed and writes the
// managed block last in its user.js, keeping other lines.
func Prepare(dir, socket string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "user.js")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	rest := strings.TrimRight(removeBlock(string(old)), "\n")
	content := Block(socket)
	if rest != "" {
		content = rest + "\n\n" + content
	}

	tmp, err := os.CreateTemp(dir, ".user.js.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Prepared reports whether dir's user.js ends with the managed block for socket.
func Prepared(dir, socket string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, "user.js"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.HasSuffix(string(b), Block(socket)), nil
}

// removeBlock drops every managed block from s.
func removeBlock(s string) string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(line, "// BEGIN sigsocks"):
			inBlock = true
		case inBlock && strings.HasPrefix(line, endMarker):
			inBlock = false
		case !inBlock:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// SocketName names the socket after the profile folder, e.g.
// ".../librewolf-profile" becomes "librewolf.sock".
func SocketName(profileDir string) string {
	base := strings.TrimSuffix(filepath.Base(profileDir), "-profile")
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, base)
	if name == "" || strings.Trim(name, ".") == "" {
		name = "profile"
	}
	return name + ".sock"
}

// InUse reports whether a browser has the profile open. The browser keeps a
// write lock on <profile>/.parentlock for as long as it runs, and the kernel
// drops it when the browser exits, however it exits. A profile with no such
// file is not in use.
func InUse(dir string) bool {
	f, err := os.Open(filepath.Join(dir, ".parentlock"))
	if err != nil {
		return false
	}
	defer f.Close()
	// Ask whether a read lock would conflict, which only a write lock does.
	lk := syscall.Flock_t{Type: syscall.F_RDLCK, Whence: 0}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk); err != nil {
		return false
	}
	return lk.Type != syscall.F_UNLCK
}
