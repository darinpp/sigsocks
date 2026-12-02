package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChoosePrimary(t *testing.T) {
	up := map[string]bool{"en0": true, "en12": true}
	isUp := func(name string) bool { return up[name] }
	for _, tc := range []struct {
		name  string
		state netState
		want  string
	}{
		{"the IPv4 primary", netState{primary: []string{"en0", "en12"}}, "en0"},
		{"the IPv6 primary when IPv4 has none", netState{primary: []string{"", "en12"}}, "en12"},
		{"service order when the primary is a tunnel", netState{
			primary: []string{"utun4", "utun4"},
			order:   []string{"vpn", "wifi", "iphone"},
			ifaces:  map[string][]string{"vpn": {"utun4"}, "wifi": {"en0"}, "iphone": {"en12"}},
		}, "en0"},
		{"the next service when the first is down", netState{
			order:  []string{"ethernet", "iphone", "wifi"},
			ifaces: map[string][]string{"ethernet": {"en7"}, "iphone": {"en12"}, "wifi": {"en0"}},
		}, "en12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := choosePrimary(tc.state, isUp)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestChoosePrimaryFindsNothing(t *testing.T) {
	_, err := choosePrimary(netState{
		primary: []string{"utun4", ""},
		order:   []string{"vpn"},
		ifaces:  map[string][]string{"vpn": {"utun4"}},
	}, func(string) bool { return false })
	require.ErrorIs(t, err, ErrInterfaceDown)
}

func TestUsableRejectsLoopbackDownAndTunnels(t *testing.T) {
	require.False(t, usable("lo0"))
	require.False(t, usable("gif0"))
	require.False(t, usable("nope0"))
	ifs, err := net.Interfaces()
	require.NoError(t, err)
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagPointToPoint != 0 {
			// A tunnel, such as utun.
			require.False(t, usable(ifi.Name))
		}
	}
}

// With Auto, every connection asks for the interface again, and switches are
// logged.
func TestAutoFollowsThePrimaryInterface(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	lo, err := net.InterfaceByName("lo0")
	require.NoError(t, err)

	e, err := New("AUTO", nil)
	require.NoError(t, err)
	current, noneErr := "lo0", error(nil)
	e.primary = func() (string, error) { return current, noneErr }
	var logged []string
	e.LogSwitches(func(format string, v ...any) { logged = append(logged, fmt.Sprintf(format, v...)) })
	require.Equal(t, "auto (lo0)", e.Interface())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range 2 {
		c, err := e.Dial(ctx, ln.Addr().String())
		require.NoError(t, err)
		require.Equal(t, lo.Index, boundIndex(t, c, false))
		c.Close()
	}

	// gif0 exists on macOS but is not up.
	current = "gif0"
	_, err = e.Dial(ctx, ln.Addr().String())
	require.ErrorIs(t, err, ErrInterfaceDown)

	noneErr = fmt.Errorf("no connected interface outside tunnels: %w", ErrInterfaceDown)
	_, err = e.Dial(ctx, ln.Addr().String())
	require.ErrorIs(t, err, ErrInterfaceDown)
	require.True(t, strings.HasPrefix(e.Interface(), "auto (none now: "))

	require.Equal(t, []string{"interface auto: using lo0", "interface auto: switched from lo0 to gif0"}, logged)
}

// With Auto and dhcp, DNS servers come from the interface chosen for the query.
func TestAutoNetworkDNSUsesTheChosenInterface(t *testing.T) {
	server, _ := fakeDNS(t, net.IPv4(192, 0, 2, 9))
	e, err := New(Auto, []string{NetworkDNS})
	require.NoError(t, err)
	e.primary = func() (string, error) { return "lo0", nil }
	var asked []string
	e.networkDNS = func(iface string) ([]string, error) {
		asked = append(asked, iface)
		if iface != "lo0" {
			return nil, errors.New("wrong interface")
		}
		return []string{server}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := e.LookupIP(ctx, "auto.example")
	require.NoError(t, err)
	require.Len(t, ips, 1)
	require.Equal(t, "192.0.2.9", ips[0].String())
	require.NotEmpty(t, asked)
	for _, iface := range asked {
		require.Equal(t, "lo0", iface)
	}
}

// TestPrimaryOnThisMac reads which interface Auto picks here, when
// SIGSOCKS_NET=1.
func TestPrimaryOnThisMac(t *testing.T) {
	if os.Getenv("SIGSOCKS_NET") == "" {
		t.Skip("set SIGSOCKS_NET=1 to run")
	}
	s, ok := readNetState()
	require.True(t, ok)
	t.Logf("primary %v, %d services in order, connected: %v", s.primary, len(s.order), s.ifaces)
	name, err := primaryInterface()
	require.NoError(t, err)
	t.Logf("auto picks %s", name)
	require.True(t, usable(name))
}
