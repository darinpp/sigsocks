// Package egress opens outbound connections and DNS queries bound to one
// network interface.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// DefaultDNS are the resolvers used when none are configured.
var DefaultDNS = []string{"1.1.1.1", "1.0.0.1"}

// NetworkDNS, as the only DNS server, means the servers the interface's network
// provides, looked up for every query.
const NetworkDNS = "dhcp"

// ErrInterfaceDown means the interface is missing or not up, and matches
// syscall.ENETDOWN with errors.Is.
var ErrInterfaceDown error = interfaceDown{}

type interfaceDown struct{}

func (interfaceDown) Error() string        { return "interface is down" }
func (interfaceDown) Is(target error) bool { return target == syscall.ENETDOWN }

const dialTimeout = 30 * time.Second

// Egress dials through one interface.
type Egress struct {
	iface      string
	dns        []string // host:port; nil with NetworkDNS
	networkDNS func(iface string) ([]string, error)
	next       atomic.Uint32
	resolver   *net.Resolver
}

// New checks that iface exists and normalizes the DNS servers, where none means
// DefaultDNS and just NetworkDNS means the network's own.
func New(iface string, dns []string) (*Egress, error) {
	if _, err := net.InterfaceByName(iface); err != nil {
		return nil, fmt.Errorf("interface %s: %w", iface, err)
	}
	if len(dns) == 0 {
		dns = DefaultDNS
	}
	e := &Egress{iface: iface}
	if len(dns) == 1 && strings.EqualFold(dns[0], NetworkDNS) {
		e.networkDNS = networkDNS
	} else {
		for _, s := range dns {
			if strings.EqualFold(s, NetworkDNS) {
				return nil, fmt.Errorf("DNS servers: %s can't be combined with other servers", NetworkDNS)
			}
			addr, err := dnsAddr(s)
			if err != nil {
				return nil, err
			}
			e.dns = append(e.dns, addr)
		}
	}
	e.resolver = &net.Resolver{PreferGo: true, Dial: e.dialDNS}
	return e, nil
}

func dnsAddr(s string) (string, error) {
	if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
		return net.JoinHostPort(ip.String(), "53"), nil
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || net.ParseIP(host) == nil || port == "" {
		return "", fmt.Errorf("DNS server %q: want an IP address, optionally with :port, or %s", s, NetworkDNS)
	}
	return net.JoinHostPort(host, port), nil
}

// parseServers turns whitespace-separated DNS server IPs into host:port
// addresses, giving link-local IPv6 ones iface as their zone.
func parseServers(list, iface string) []string {
	var out []string
	for _, s := range strings.Fields(list) {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			continue
		}
		if ip.Is6() && ip.Zone() == "" && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
			ip = ip.WithZone(iface)
		}
		out = append(out, netip.AddrPortFrom(ip, 53).String())
	}
	return out
}

// Interface returns the interface name.
func (e *Egress) Interface() string { return e.iface }

// Servers returns the DNS servers queries go to now, as host:port.
func (e *Egress) Servers() ([]string, error) {
	if e.networkDNS != nil {
		return e.networkDNS(e.iface)
	}
	return append([]string(nil), e.dns...), nil
}

// DNS describes the DNS servers for logs: "1.1.1.1:53,1.0.0.1:53", or for
// NetworkDNS "dhcp (192.168.1.1:53)".
func (e *Egress) DNS() string {
	servers, err := e.Servers()
	if e.networkDNS == nil {
		return strings.Join(servers, ",")
	}
	if err != nil {
		return fmt.Sprintf("%s (none now: %v)", NetworkDNS, err)
	}
	return fmt.Sprintf("%s (%s)", NetworkDNS, strings.Join(servers, ","))
}

// index returns the interface's current index, or ErrInterfaceDown if it is
// missing or not up.
func (e *Egress) index() (int, error) {
	ifi, err := net.InterfaceByName(e.iface)
	if err != nil || ifi.Flags&net.FlagUp == 0 {
		return 0, fmt.Errorf("%s: %w", e.iface, ErrInterfaceDown)
	}
	return ifi.Index, nil
}

// Control returns a net.Dialer Control function that binds each socket to the
// interface with the given index.
func Control(index int) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		level, opt := syscall.IPPROTO_IP, syscall.IP_BOUND_IF
		if strings.HasSuffix(network, "6") {
			level, opt = syscall.IPPROTO_IPV6, syscall.IPV6_BOUND_IF
		}
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), level, opt, index)
		}); err != nil {
			return err
		}
		if serr != nil {
			return fmt.Errorf("binding %s socket to interface %d: %w", network, index, serr)
		}
		return nil
	}
}

func (e *Egress) dialer() (*net.Dialer, error) {
	idx, err := e.index()
	if err != nil {
		return nil, err
	}
	return &net.Dialer{Timeout: dialTimeout, Control: Control(idx), Resolver: e.resolver}, nil
}

// Dial connects over TCP through the interface to address, resolving names with
// the configured DNS servers.
func (e *Egress) Dial(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if net.ParseIP(host) == nil && !strings.HasSuffix(host, ".") {
		host += "."
	}
	d, err := e.dialer()
	if err != nil {
		return nil, err
	}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		e.fixDNSError(err)
	}
	return c, err
}

// fixDNSError names the servers queries actually went to in a lookup error.
func (e *Egress) fixDNSError(err error) {
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) {
		return
	}
	servers, serr := e.Servers()
	switch {
	case e.networkDNS == nil:
		dnsErr.Server = strings.Join(servers, ",")
	case serr != nil:
		dnsErr.Server = NetworkDNS
	default:
		dnsErr.Server = NetworkDNS + " " + strings.Join(servers, ",")
	}
	dnsErr.Server += " via " + e.iface
}

// dialDNS connects to the configured DNS servers in turn, ignoring the one Go's
// resolver picked.
func (e *Egress) dialDNS(ctx context.Context, network, _ string) (net.Conn, error) {
	d, err := e.dialer()
	if err != nil {
		return nil, err
	}
	d.Resolver = nil
	servers, err := e.Servers()
	if err != nil {
		return nil, err
	}
	server := servers[int(e.next.Add(1)-1)%len(servers)]
	return d.DialContext(ctx, network, server)
}

// LookupIP resolves host through the interface.
func (e *Egress) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	if !strings.HasSuffix(host, ".") {
		host += "."
	}
	ips, err := e.resolver.LookupIP(ctx, "ip", host)
	if err != nil {
		e.fixDNSError(err)
	}
	return ips, err
}
