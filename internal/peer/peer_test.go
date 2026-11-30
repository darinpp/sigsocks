package peer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeChecker struct {
	allow map[int]bool // by PID
	calls int
}

func (f *fakeChecker) Check(tok AuditToken) Result {
	f.calls++
	return Result{PID: tok.PID(), PIDVersion: tok.PIDVersion(), Allowed: f.allow[tok.PID()], Rule: "fake"}
}

func token(pid, pidVersion int) AuditToken {
	var t AuditToken
	t[5], t[7] = uint32(pid), uint32(pidVersion)
	return t
}

func TestGateCachesPassPerProcessInstance(t *testing.T) {
	f := &fakeChecker{allow: map[int]bool{100: true}}
	g := NewGate(f)

	r, cached := g.Check(token(100, 1))
	require.True(t, r.Allowed)
	require.False(t, cached)

	r, cached = g.Check(token(100, 1))
	require.True(t, r.Allowed)
	require.True(t, cached)
	require.Equal(t, 1, f.calls)

	// Same PID, new process instance: must be checked again.
	_, cached = g.Check(token(100, 2))
	require.False(t, cached)
	require.Equal(t, 2, f.calls)
}

func TestGateDoesNotCacheRefusals(t *testing.T) {
	f := &fakeChecker{allow: map[int]bool{}}
	g := NewGate(f)
	for range 3 {
		r, cached := g.Check(token(200, 1))
		require.False(t, r.Allowed)
		require.False(t, cached)
	}
	require.Equal(t, 3, f.calls)
}

func TestGateCacheIsBounded(t *testing.T) {
	f := &fakeChecker{allow: map[int]bool{}}
	for pid := 1; pid <= maxCached+1; pid++ {
		f.allow[pid] = true
	}
	g := NewGate(f)
	for pid := 1; pid <= maxCached+1; pid++ {
		g.Check(token(pid, 1))
	}
	require.LessOrEqual(t, len(g.passed), maxCached)
}

func TestResultString(t *testing.T) {
	r := Result{PID: 7, PIDVersion: 3, Path: "/bin/x", Reason: "nope"}
	require.Equal(t, `reject reason="nope" pid=7 pidver=3 path="/bin/x" team="" id=""`, r.String())
}
