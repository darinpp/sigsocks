package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// boundIndex reads back the interface a connected socket is bound to.
func boundIndex(t *testing.T, c net.Conn, v6 bool) int {
	t.Helper()
	raw, err := c.(*net.TCPConn).SyscallConn()
	require.NoError(t, err)
	level, opt := syscall.IPPROTO_IP, syscall.IP_BOUND_IF
	if v6 {
		level, opt = syscall.IPPROTO_IPV6, syscall.IPV6_BOUND_IF
	}
	var idx int
	var gerr error
	require.NoError(t, raw.Control(func(fd uintptr) { idx, gerr = syscall.GetsockoptInt(int(fd), level, opt) }))
	require.NoError(t, gerr)
	return idx
}

func TestControlBindsSocket(t *testing.T) {
	lo, err := net.InterfaceByName("lo0")
	require.NoError(t, err)
	for _, tc := range []struct {
		network, listen string
		v6              bool
	}{
		{"tcp4", "127.0.0.1:0", false},
		{"tcp6", "[::1]:0", true},
	} {
		t.Run(tc.network, func(t *testing.T) {
			ln, err := net.Listen(tc.network, tc.listen)
			if err != nil {
				t.Skip(err)
			}
			defer ln.Close()
			d := net.Dialer{Control: Control(lo.Index)}
			c, err := d.Dial(tc.network, ln.Addr().String())
			require.NoError(t, err)
			defer c.Close()
			require.Equal(t, lo.Index, boundIndex(t, c, tc.v6))
		})
	}
}

// Bound to en0, a socket can't reach a loopback address.
func TestBoundSocketDoesNotUseOtherInterfaces(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	e, err := New("en0", nil)
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := e.Dial(ctx, ln.Addr().String())
	if err == nil {
		c.Close()
	}
	require.Error(t, err)
	t.Log(err)
}

func TestDownInterfaceFails(t *testing.T) {
	// gif0 exists on macOS but is not up.
	e, err := New("gif0", nil)
	if err != nil {
		t.Skip(err)
	}
	_, err = e.Dial(context.Background(), "192.0.2.1:80")
	require.ErrorIs(t, err, ErrInterfaceDown)
}

func TestNewChecksInput(t *testing.T) {
	_, err := New("nope0", nil)
	require.Error(t, err)
	// A DNS server must be an IP address, not a name.
	_, err = New("lo0", []string{"dns.example"})
	require.Error(t, err)
	e, err := New("lo0", []string{"9.9.9.9", "[2620:fe::fe]:5353", "149.112.112.112:53"})
	require.NoError(t, err)
	require.Equal(t, "9.9.9.9:53,[2620:fe::fe]:5353,149.112.112.112:53", e.DNS())
	_, err = New("lo0", []string{"dhcp", "1.1.1.1"})
	require.Error(t, err)
	e, err = New("lo0", []string{"DHCP"})
	require.NoError(t, err)
	require.NotNil(t, e.networkDNS)
}

func TestParseServers(t *testing.T) {
	got := parseServers("192.168.1.1\nfe80::1\nfe80::2%en5\n2001:db8::53\nnot-an-ip\n", "en0")
	want := []string{"192.168.1.1:53", "[fe80::1%en0]:53", "[fe80::2%en5]:53", "[2001:db8::53]:53"}
	require.Equal(t, want, got)
}

// TestNetworkDNSFollowsTheNetwork checks that with dhcp every query asks for
// the network's servers again.
func TestNetworkDNSFollowsTheNetwork(t *testing.T) {
	first, firstNames := fakeDNS(t, net.IPv4(192, 0, 2, 1))
	second, secondNames := fakeDNS(t, net.IPv4(192, 0, 2, 2))
	e, err := New("lo0", []string{NetworkDNS})
	require.NoError(t, err)
	current := []string{first}
	var down error
	e.networkDNS = func(iface string) ([]string, error) {
		if iface != "lo0" {
			return nil, fmt.Errorf("asked for the servers of %s", iface)
		}
		return current, down
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range []struct {
		server string
		names  <-chan string
		want   net.IP
	}{{first, firstNames, net.IPv4(192, 0, 2, 1)}, {second, secondNames, net.IPv4(192, 0, 2, 2)}} {
		current = []string{c.server}
		ips, err := e.LookupIP(ctx, "network.example")
		require.NoError(t, err)
		require.Len(t, ips, 1)
		require.Equal(t, c.want.String(), ips[0].String())
		<-c.names
		require.Equal(t, "dhcp ("+c.server+")", e.DNS())
	}

	down = errors.New("lo0 is not connected to a network")
	_, err = e.LookupIP(ctx, "network.example")
	require.EqualError(t, err, "lookup network.example. on dhcp via lo0: lo0 is not connected to a network")
}

// TestNetworkDNSOnThisMac reads the DNS servers the primary interface's network
// provides, when SIGSOCKS_NET=1.
func TestNetworkDNSOnThisMac(t *testing.T) {
	if os.Getenv("SIGSOCKS_NET") == "" {
		t.Skip("set SIGSOCKS_NET=1 to run")
	}
	name, err := primaryInterface()
	require.NoError(t, err)
	servers, err := networkDNS(name)
	require.NoError(t, err)
	t.Logf("%s's network provides %v", name, servers)
	// lo0 has no network service.
	_, err = networkDNS("lo0")
	require.Error(t, err)
}

// TestRealNetwork resolves and connects through the primary interface to the
// public internet, when SIGSOCKS_NET=1.
func TestRealNetwork(t *testing.T) {
	if os.Getenv("SIGSOCKS_NET") == "" {
		t.Skip("set SIGSOCKS_NET=1 to run")
	}
	e, err := New(Auto, nil)
	require.NoError(t, err)
	name, err := primaryInterface()
	require.NoError(t, err)
	ifi, err := net.InterfaceByName(name)
	require.NoError(t, err)
	addrs, err := ifi.Addrs()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ips, err := e.LookupIP(ctx, "example.com")
	require.NoError(t, err)
	t.Logf("example.com -> %v", ips)

	c, err := e.Dial(ctx, "example.com:443")
	require.NoError(t, err)
	defer c.Close()
	t.Logf("connected %v -> %v; %s has %v", c.LocalAddr(), c.RemoteAddr(), name, addrs)
	var ifIPs []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			ifIPs = append(ifIPs, n.IP.String())
		}
	}
	require.Contains(t, ifIPs, c.LocalAddr().(*net.TCPAddr).IP.String())
}

// fakeDNS answers A queries for any name with ip and returns its address and a
// channel of the names it was asked.
func fakeDNS(t *testing.T, ip net.IP) (string, <-chan string) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { pc.Close() })
	names := make(chan string, 16)
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			// Question: labels from offset 12 to a zero byte, then type and class.
			i, name := 12, ""
			for i < n && q[i] != 0 {
				l := int(q[i])
				name += string(q[i+1:i+1+l]) + "."
				i += 1 + l
			}
			qend := i + 5
			qtype := int(q[i+1])<<8 | int(q[i+2])
			select {
			case names <- name:
			default:
			}
			resp := append([]byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, q[12:qend]...)
			if qtype == 1 { // A
				resp[7] = 1
				resp = append(resp, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
				resp = append(resp, ip.To4()...)
			}
			pc.WriteTo(resp, from)
		}
	}()
	return pc.LocalAddr().String(), names
}

// Queries go to the configured server, with absolute names.
func TestLookupUsesConfiguredServer(t *testing.T) {
	server, names := fakeDNS(t, net.IPv4(192, 0, 2, 7))
	e, err := New("lo0", []string{server})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := e.LookupIP(ctx, "only-the-fake-server-knows.example")
	require.NoError(t, err)
	require.Len(t, ips, 1)
	require.Equal(t, "192.0.2.7", ips[0].String())
	require.Equal(t, "only-the-fake-server-knows.example.", <-names)
}
