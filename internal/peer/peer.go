// Package peer decides whether the process on the other end of a Unix socket
// may use the proxy, based on its code signature.
package peer

import (
	"fmt"
	"sync"
)

// AuditToken is a macOS audit_token_t, which names one process instance.
type AuditToken [8]uint32

// PID returns the process ID stored in the token (audit_token_to_pid).
func (t AuditToken) PID() int { return int(t[5]) }

// PIDVersion returns the PID generation stored in the token
// (audit_token_to_pidversion).
func (t AuditToken) PIDVersion() int { return int(t[7]) }

// Rule is one code-signing requirement that a peer may satisfy.
type Rule struct {
	Name        string // shown in logs, e.g. "firefox"
	Requirement string // code requirement language, e.g. `anchor apple generic and ...`
}

// Result is the outcome of checking one peer.
type Result struct {
	PID        int
	PIDVersion int
	Path       string // main executable, best effort
	TeamID     string // empty for unsigned, ad-hoc and Apple platform code
	Identifier string // code-signing identifier, e.g. "org.mozilla.firefox"
	Allowed    bool
	Rule       string // name of the rule that matched, when Allowed
	Reason     string // why the peer was refused, when not Allowed
}

func (r Result) String() string {
	verdict := "accept rule=" + r.Rule
	if !r.Allowed {
		verdict = fmt.Sprintf("reject reason=%q", r.Reason)
	}
	return fmt.Sprintf("%s pid=%d pidver=%d path=%q team=%q id=%q",
		verdict, r.PID, r.PIDVersion, r.Path, r.TeamID, r.Identifier)
}

// Checker validates a peer's code signature against the configured rules.
type Checker interface {
	Check(AuditToken) Result
}

// maxCached is the most passes the cache holds before it is cleared.
const maxCached = 1024

// Gate wraps a Checker and caches passes, not refusals, per PID and PID
// version.
type Gate struct {
	checker Checker

	mu     sync.Mutex
	passed map[[2]int]Result
}

// NewGate returns a Gate that asks c about processes it has not yet passed.
func NewGate(c Checker) *Gate {
	return &Gate{checker: c, passed: make(map[[2]int]Result)}
}

// Check returns the result for the process named by tok, and whether it came
// from the cache.
func (g *Gate) Check(tok AuditToken) (r Result, cached bool) {
	key := [2]int{tok.PID(), tok.PIDVersion()}

	if r, ok := g.lookup(key); ok {
		return r, true
	}
	r = g.checker.Check(tok)
	if r.Allowed {
		g.store(key, r)
	}
	return r, false
}

func (g *Gate) lookup(key [2]int) (Result, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.passed[key]
	return r, ok
}

func (g *Gate) store(key [2]int, r Result) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.passed) >= maxCached {
		clear(g.passed)
	}
	g.passed[key] = r
}
