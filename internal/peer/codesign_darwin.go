package peer

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <errno.h>
#include <stdlib.h>
#include <libproc.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

// Reads the audit token of the process connected to a Unix socket.
static int sigsocks_peer_token(int fd, audit_token_t *tok) {
	socklen_t len = sizeof(*tok);
	if (getsockopt(fd, SOL_LOCAL, LOCAL_PEERTOKEN, tok, &len) != 0) return errno;
	if (len != sizeof(*tok)) return EINVAL;
	return 0;
}

static void sigsocks_cfstring(CFTypeRef v, char *buf, size_t len) {
	buf[0] = 0;
	if (v && CFGetTypeID(v) == CFStringGetTypeID())
		CFStringGetCString((CFStringRef)v, buf, len, kCFStringEncodingUTF8);
}

// Compiles a requirement string, writing the parser's message to err on
// failure.
static OSStatus sigsocks_compile(const char *text, CFTypeRef *out, char *err, size_t errlen) {
	err[0] = 0;
	CFStringRef s = CFStringCreateWithCString(NULL, text, kCFStringEncodingUTF8);
	if (!s) return errSecAllocate;
	CFErrorRef cferr = NULL;
	SecRequirementRef req = NULL;
	OSStatus st = SecRequirementCreateWithStringAndErrors(s, kSecCSDefaultFlags, &cferr, &req);
	CFRelease(s);
	if (cferr) {
		CFDictionaryRef info = CFErrorCopyUserInfo(cferr);
		if (info) {
			sigsocks_cfstring(CFDictionaryGetValue(info, kSecCFErrorRequirementSyntax), err, errlen);
			CFRelease(info);
		}
		if (!err[0]) {
			CFStringRef d = CFErrorCopyDescription(cferr);
			if (d) { sigsocks_cfstring(d, err, errlen); CFRelease(d); }
		}
		CFRelease(cferr);
	}
	*out = req;
	return st;
}

static void sigsocks_release(CFTypeRef v) { if (v) CFRelease(v); }

static void sigsocks_status_message(OSStatus st, char *buf, size_t len) {
	buf[0] = 0;
	CFStringRef s = SecCopyErrorMessageString(st, NULL);
	if (s) { sigsocks_cfstring(s, buf, len); CFRelease(s); }
}

typedef struct {
	OSStatus guest;        // status of SecCodeCopyGuestWithAttributes
	int      matched;      // index of the first requirement that passed, or -1
	char     team[64];
	char     ident[256];
	char     path[PROC_PIDPATHINFO_MAXSIZE];
} sigsocks_result;

// Checks the process named by tok against each requirement until one passes,
// putting reqs[i]'s result in statuses[i].
static void sigsocks_check(const audit_token_t *tok, const CFTypeRef *reqs, int nreqs,
                           OSStatus *statuses, sigsocks_result *res) {
	res->matched = -1;
	res->team[0] = res->ident[0] = res->path[0] = 0;

	CFDataRef data = CFDataCreate(NULL, (const UInt8 *)tok, sizeof(*tok));
	if (!data) { res->guest = errSecAllocate; return; }
	const void *keys[] = { kSecGuestAttributeAudit };
	const void *vals[] = { data };
	CFDictionaryRef attrs = CFDictionaryCreate(NULL, keys, vals, 1,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFRelease(data);
	if (!attrs) { res->guest = errSecAllocate; return; }

	SecCodeRef code = NULL;
	res->guest = SecCodeCopyGuestWithAttributes(NULL, attrs, kSecCSDefaultFlags, &code);
	CFRelease(attrs);
	if (res->guest != errSecSuccess) return;

	for (int i = 0; i < nreqs; i++) {
		statuses[i] = SecCodeCheckValidity(code, kSecCSDefaultFlags, (SecRequirementRef)reqs[i]);
		if (statuses[i] == errSecSuccess) { res->matched = i; break; }
	}

	SecStaticCodeRef st = NULL;
	if (SecCodeCopyStaticCode(code, kSecCSDefaultFlags, &st) == errSecSuccess) {
		CFDictionaryRef info = NULL;
		if (SecCodeCopySigningInformation(st, kSecCSSigningInformation, &info) == errSecSuccess && info) {
			sigsocks_cfstring(CFDictionaryGetValue(info, kSecCodeInfoTeamIdentifier), res->team, sizeof(res->team));
			sigsocks_cfstring(CFDictionaryGetValue(info, kSecCodeInfoIdentifier), res->ident, sizeof(res->ident));
			CFTypeRef exe = CFDictionaryGetValue(info, kSecCodeInfoMainExecutable);
			if (exe && CFGetTypeID(exe) == CFURLGetTypeID())
				CFURLGetFileSystemRepresentation((CFURLRef)exe, true, (UInt8 *)res->path, sizeof(res->path));
			CFRelease(info);
		}
		CFRelease(st);
	}
	CFRelease(code);
}

static void sigsocks_pid_path(int pid, char *buf, size_t len) {
	buf[0] = 0;
	if (proc_pidpath(pid, buf, (uint32_t)len) <= 0) buf[0] = 0;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// PeerToken returns the audit token of the process connected to conn.
func PeerToken(conn *net.UnixConn) (AuditToken, error) {
	var tok AuditToken
	raw, err := conn.SyscallConn()
	if err != nil {
		return tok, err
	}
	var rc C.int
	if err := raw.Control(func(fd uintptr) {
		rc = C.sigsocks_peer_token(C.int(fd), (*C.audit_token_t)(unsafe.Pointer(&tok)))
	}); err != nil {
		return tok, err
	}
	if rc != 0 {
		return tok, fmt.Errorf("getsockopt LOCAL_PEERTOKEN: %w", syscall.Errno(rc))
	}
	return tok, nil
}

// SecChecker checks peers with Security.framework against requirements compiled
// once.
type SecChecker struct {
	names []string
	reqs  []C.CFTypeRef
}

// NewSecChecker compiles rules, failing if there are none or any is invalid.
func NewSecChecker(rules []Rule) (*SecChecker, error) {
	if len(rules) == 0 {
		return nil, errors.New("no code requirements configured")
	}
	c := &SecChecker{}
	for _, r := range rules {
		text := C.CString(r.Requirement)
		var req C.CFTypeRef
		var msg [512]C.char
		st := C.sigsocks_compile(text, &req, &msg[0], C.size_t(len(msg)))
		C.free(unsafe.Pointer(text))
		if st != C.errSecSuccess {
			c.Close()
			detail := strings.TrimSpace(C.GoString(&msg[0]))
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

// Close releases the compiled requirements.
func (c *SecChecker) Close() {
	for _, r := range c.reqs {
		C.sigsocks_release(r)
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

	var res C.sigsocks_result
	statuses := make([]C.OSStatus, len(c.reqs))
	C.sigsocks_check((*C.audit_token_t)(unsafe.Pointer(&tok)), &c.reqs[0], C.int(len(c.reqs)), &statuses[0], &res)
	runtime.KeepAlive(c)

	r.TeamID = C.GoString(&res.team[0])
	r.Identifier = C.GoString(&res.ident[0])
	r.Path = C.GoString(&res.path[0])
	if r.Path == "" {
		r.Path = pidPath(r.PID)
	}

	if res.guest != C.errSecSuccess {
		r.Reason = "no code object for process: " + statusMessage(res.guest)
		return r
	}
	if res.matched >= 0 {
		r.Allowed = true
		r.Rule = c.names[res.matched]
		return r
	}
	reasons := make([]string, len(c.names))
	for i, name := range c.names {
		reasons[i] = name + ": " + statusMessage(statuses[i])
	}
	r.Reason = strings.Join(reasons, "; ")
	return r
}

func statusMessage(st C.OSStatus) string {
	var buf [256]C.char
	C.sigsocks_status_message(st, &buf[0], C.size_t(len(buf)))
	if msg := C.GoString(&buf[0]); msg != "" {
		return fmt.Sprintf("%s (%d)", msg, int(st))
	}
	return fmt.Sprintf("OSStatus %d", int(st))
}

func pidPath(pid int) string {
	var buf [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	C.sigsocks_pid_path(C.int(pid), &buf[0], C.size_t(len(buf)))
	return C.GoString(&buf[0])
}
