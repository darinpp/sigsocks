package peer

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/darinpp/sigsocks/internal/cf"
	"github.com/ebitengine/purego"
)

const (
	securityPath = "/System/Library/Frameworks/Security.framework/Security"
	libSystem    = "/usr/lib/libSystem.B.dylib"

	solLocal       = 0     // SOL_LOCAL
	localPeerToken = 0x006 // LOCAL_PEERTOKEN

	errSecSuccess  = 0
	errSecAllocate = -108

	kSecCSDefaultFlags       = 0
	kSecCSSigningInformation = 1 << 1

	procPidPathInfoMaxSize = 4 * 1024 // PROC_PIDPATHINFO_MAXSIZE
)

// osStatus is a Security.framework result code (OSStatus).
type osStatus = int32

var (
	secRequirementCreate func(text uintptr, flags uint32, cferr, req *uintptr) osStatus
	secGuestCopy         func(host, attrs uintptr, flags uint32, code *uintptr) osStatus
	secCheckValidity     func(code uintptr, flags uint32, req uintptr) osStatus
	secCopyStaticCode    func(code uintptr, flags uint32, static *uintptr) osStatus
	secCopySigningInfo   func(static uintptr, flags uint32, info *uintptr) osStatus
	secCopyErrorMessage  func(status osStatus, reserved uintptr) uintptr
	procPidPath          func(pid int32, buf *byte, size uint32) int32

	kSecGuestAttributeAudit      uintptr
	kSecCFErrorRequirementSyntax uintptr
	kSecCodeInfoTeamIdentifier   uintptr
	kSecCodeInfoIdentifier       uintptr
	kSecCodeInfoMainExecutable   uintptr
)

func init() {
	sec := cf.Open(securityPath)
	sys := cf.Open(libSystem)
	purego.RegisterLibFunc(&secRequirementCreate, sec, "SecRequirementCreateWithStringAndErrors")
	purego.RegisterLibFunc(&secGuestCopy, sec, "SecCodeCopyGuestWithAttributes")
	purego.RegisterLibFunc(&secCheckValidity, sec, "SecCodeCheckValidity")
	purego.RegisterLibFunc(&secCopyStaticCode, sec, "SecCodeCopyStaticCode")
	purego.RegisterLibFunc(&secCopySigningInfo, sec, "SecCodeCopySigningInformation")
	purego.RegisterLibFunc(&secCopyErrorMessage, sec, "SecCopyErrorMessageString")
	purego.RegisterLibFunc(&procPidPath, sys, "proc_pidpath")
	kSecGuestAttributeAudit = cf.Const(sec, "kSecGuestAttributeAudit")
	kSecCFErrorRequirementSyntax = cf.Const(sec, "kSecCFErrorRequirementSyntax")
	kSecCodeInfoTeamIdentifier = cf.Const(sec, "kSecCodeInfoTeamIdentifier")
	kSecCodeInfoIdentifier = cf.Const(sec, "kSecCodeInfoIdentifier")
	kSecCodeInfoMainExecutable = cf.Const(sec, "kSecCodeInfoMainExecutable")
}

// PeerToken returns the audit token of the process connected to conn.
func PeerToken(conn *net.UnixConn) (AuditToken, error) {
	var tok AuditToken
	raw, err := conn.SyscallConn()
	if err != nil {
		return tok, err
	}
	var errno syscall.Errno
	size := uint32(unsafe.Sizeof(tok))
	if err := raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerToken,
			uintptr(unsafe.Pointer(&tok)), uintptr(unsafe.Pointer(&size)), 0)
	}); err != nil {
		return tok, err
	}
	if errno == 0 && size != uint32(unsafe.Sizeof(tok)) {
		errno = syscall.EINVAL
	}
	if errno != 0 {
		return tok, fmt.Errorf("getsockopt LOCAL_PEERTOKEN: %w", errno)
	}
	return tok, nil
}

// SecChecker checks peers with Security.framework against requirements compiled
// once.
type SecChecker struct {
	names []string
	reqs  []uintptr
}

// NewSecChecker compiles rules, failing if there are none or any is invalid.
func NewSecChecker(rules []Rule) (*SecChecker, error) {
	if len(rules) == 0 {
		return nil, errors.New("no code requirements configured")
	}
	c := &SecChecker{}
	for _, r := range rules {
		req, detail, st := compile(r.Requirement)
		if st != errSecSuccess {
			c.Close()
			if detail == "" {
				detail = statusMessage(st)
			}
			return nil, fmt.Errorf("requirement %q: %s", r.Name, detail)
		}
		c.names = append(c.names, r.Name)
		c.reqs = append(c.reqs, req)
	}
	runtime.SetFinalizer(c, (*SecChecker).Close)
	return c, nil
}

// compile compiles a requirement string. On failure it returns the status and
// the parser's message, if there is one.
func compile(text string) (req uintptr, detail string, st osStatus) {
	s := cf.NewString(text)
	if s == 0 {
		return 0, "", errSecAllocate
	}
	defer cf.Release(s)
	var cferr uintptr
	st = secRequirementCreate(s, kSecCSDefaultFlags, &cferr, &req)
	if cferr != 0 {
		if info := cf.ErrorCopyUserInfo(cferr); info != 0 {
			detail = cf.GoString(cf.DictionaryGetValue(info, kSecCFErrorRequirementSyntax))
			cf.Release(info)
		}
		if detail == "" {
			if d := cf.ErrorCopyDescription(cferr); d != 0 {
				detail = cf.GoString(d)
				cf.Release(d)
			}
		}
		cf.Release(cferr)
	}
	return req, strings.TrimSpace(detail), st
}

// Close releases the compiled requirements.
func (c *SecChecker) Close() {
	for _, r := range c.reqs {
		cf.Release(r)
	}
	c.reqs, c.names = nil, nil
	runtime.SetFinalizer(c, nil)
}

// Check validates the running process named by tok against each requirement.
func (c *SecChecker) Check(tok AuditToken) Result {
	r := Result{PID: tok.PID(), PIDVersion: tok.PIDVersion()}
	if len(c.reqs) == 0 {
		r.Reason = "checker closed"
		return r
	}

	code, guest := guestCode(tok)
	if guest != errSecSuccess {
		r.Path = pidPath(r.PID)
		r.Reason = "no code object for process: " + statusMessage(guest)
		return r
	}
	defer cf.Release(code)

	matched := -1
	statuses := make([]osStatus, len(c.reqs))
	for i, req := range c.reqs {
		statuses[i] = secCheckValidity(code, kSecCSDefaultFlags, req)
		if statuses[i] == errSecSuccess {
			matched = i
			break
		}
	}
	runtime.KeepAlive(c)

	r.TeamID, r.Identifier, r.Path = signingInfo(code)
	if r.Path == "" {
		r.Path = pidPath(r.PID)
	}

	if matched >= 0 {
		r.Allowed = true
		r.Rule = c.names[matched]
		return r
	}
	reasons := make([]string, len(c.names))
	for i, name := range c.names {
		reasons[i] = name + ": " + statusMessage(statuses[i])
	}
	r.Reason = strings.Join(reasons, "; ")
	return r
}

// guestCode returns the code object of the process named by tok. The caller
// releases it.
func guestCode(tok AuditToken) (code uintptr, st osStatus) {
	b := make([]byte, unsafe.Sizeof(tok))
	copy(b, unsafe.Slice((*byte)(unsafe.Pointer(&tok)), len(b)))
	data := cf.NewData(b)
	if data == 0 {
		return 0, errSecAllocate
	}
	attrs := cf.NewDictionary([]uintptr{kSecGuestAttributeAudit}, []uintptr{data})
	cf.Release(data)
	if attrs == 0 {
		return 0, errSecAllocate
	}
	defer cf.Release(attrs)
	st = secGuestCopy(0, attrs, kSecCSDefaultFlags, &code)
	return code, st
}

// signingInfo returns what the code object says about itself; any of it may be
// empty.
func signingInfo(code uintptr) (team, ident, path string) {
	var static uintptr
	if secCopyStaticCode(code, kSecCSDefaultFlags, &static) != errSecSuccess {
		return
	}
	defer cf.Release(static)
	var info uintptr
	if secCopySigningInfo(static, kSecCSSigningInformation, &info) != errSecSuccess || info == 0 {
		return
	}
	defer cf.Release(info)
	team = cf.GoString(cf.DictionaryGetValue(info, kSecCodeInfoTeamIdentifier))
	ident = cf.GoString(cf.DictionaryGetValue(info, kSecCodeInfoIdentifier))
	path = cf.FileSystemPath(cf.DictionaryGetValue(info, kSecCodeInfoMainExecutable))
	return
}

func statusMessage(st osStatus) string {
	if s := secCopyErrorMessage(st, 0); s != 0 {
		defer cf.Release(s)
		if msg := cf.GoString(s); msg != "" {
			return fmt.Sprintf("%s (%d)", msg, int(st))
		}
	}
	return fmt.Sprintf("OSStatus %d", int(st))
}

func pidPath(pid int) string {
	buf := make([]byte, procPidPathInfoMaxSize)
	n := procPidPath(int32(pid), &buf[0], uint32(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}
