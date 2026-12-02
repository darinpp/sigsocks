package egress

import (
	"fmt"
	"net"
)

// netState is what the network configuration says about which interfaces
// carry traffic.
type netState struct {
	primary []string            // the IPv4 and the IPv6 primary interface
	order   []string            // network service IDs, in the user's service order
	ifaces  map[string][]string // service ID to the interfaces it is connected on
}

// choosePrimary returns the first usable primary interface, or else the first
// usable interface of a connected service in service order.
func choosePrimary(s netState, usable func(name string) bool) (string, error) {
	for _, name := range s.primary {
		if name != "" && usable(name) {
			return name, nil
		}
	}
	for _, id := range s.order {
		for _, name := range s.ifaces[id] {
			if usable(name) {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("no connected interface outside tunnels: %w", ErrInterfaceDown)
}

// usable reports whether the interface name is up and running with a routable
// address, and is neither loopback nor point-to-point, as tunnels are.
func usable(name string) bool {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return false
	}
	const need = net.FlagUp | net.FlagRunning
	if ifi.Flags&need != need || ifi.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return false
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}
