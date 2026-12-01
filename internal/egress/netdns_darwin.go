package egress

import (
	"errors"
	"fmt"
	"strings"

	"github.com/darinpp/sigsocks/internal/cf"
	"github.com/ebitengine/purego"
)

const systemConfigurationPath = "/System/Library/Frameworks/SystemConfiguration.framework/SystemConfiguration"

var (
	scStoreCreate         func(alloc, name, callout, context uintptr) uintptr
	scKeyCreateEntity     func(alloc, domain, service, entity uintptr) uintptr
	scCopyMultiple        func(store, keys, patterns uintptr) uintptr
	scCopyValue           func(store, key uintptr) uintptr
	kSCDynamicStoreDomain uintptr // kSCDynamicStoreDomainState
	kSCCompAnyRegex       uintptr
	kSCEntNetIPv4         uintptr
	kSCEntNetIPv6         uintptr
	kSCEntNetDNS          uintptr
	kSCPropInterfaceName  uintptr
	kSCPropNetDNSServers  uintptr // kSCPropNetDNSServerAddresses
)

func init() {
	h := cf.Open(systemConfigurationPath)
	purego.RegisterLibFunc(&scStoreCreate, h, "SCDynamicStoreCreate")
	purego.RegisterLibFunc(&scKeyCreateEntity, h, "SCDynamicStoreKeyCreateNetworkServiceEntity")
	purego.RegisterLibFunc(&scCopyMultiple, h, "SCDynamicStoreCopyMultiple")
	purego.RegisterLibFunc(&scCopyValue, h, "SCDynamicStoreCopyValue")
	kSCDynamicStoreDomain = cf.Const(h, "kSCDynamicStoreDomainState")
	kSCCompAnyRegex = cf.Const(h, "kSCCompAnyRegex")
	kSCEntNetIPv4 = cf.Const(h, "kSCEntNetIPv4")
	kSCEntNetIPv6 = cf.Const(h, "kSCEntNetIPv6")
	kSCEntNetDNS = cf.Const(h, "kSCEntNetDNS")
	kSCPropInterfaceName = cf.Const(h, "kSCPropInterfaceName")
	kSCPropNetDNSServers = cf.Const(h, "kSCPropNetDNSServerAddresses")
}

// networkDNS returns the DNS servers that the network on iface provides, as
// host:port.
func networkDNS(iface string) ([]string, error) {
	found, addrs, ok := readNetworkDNS(iface)
	switch {
	case !ok:
		return nil, errors.New("reading the network configuration failed")
	case !found:
		return nil, fmt.Errorf("%s is not connected to a network", iface)
	}
	servers := parseServers(strings.Join(addrs, "\n"), iface)
	if len(servers) == 0 {
		return nil, fmt.Errorf("the network on %s provided no DNS servers", iface)
	}
	return servers, nil
}

// readNetworkDNS finds the network service on iface in the dynamic store and
// returns the DNS server addresses it lists. ok is false if the store couldn't
// be read; found is false if no service is on iface.
func readNetworkDNS(iface string) (found bool, addrs []string, ok bool) {
	name := cf.NewString("sigsocks")
	if name == 0 {
		return false, nil, false
	}
	defer cf.Release(name)
	store := scStoreCreate(0, name, 0, 0)
	if store == 0 {
		return false, nil, false
	}
	defer cf.Release(store)

	ifname := cf.NewString(iface)
	if ifname == 0 {
		return false, nil, false
	}
	defer cf.Release(ifname)

	// Patterns for State:/Network/Service/<any>/IPv4 and /IPv6.
	p4 := scKeyCreateEntity(0, kSCDynamicStoreDomain, kSCCompAnyRegex, kSCEntNetIPv4)
	p6 := scKeyCreateEntity(0, kSCDynamicStoreDomain, kSCCompAnyRegex, kSCEntNetIPv6)
	if p4 == 0 || p6 == 0 {
		for _, p := range []uintptr{p4, p6} {
			if p != 0 {
				cf.Release(p)
			}
		}
		return false, nil, false
	}
	patterns := cf.NewArray([]uintptr{p4, p6})
	cf.Release(p4)
	cf.Release(p6)
	if patterns == 0 {
		return false, nil, false
	}
	defer cf.Release(patterns)

	entities := scCopyMultiple(store, 0, patterns)
	if entities == 0 {
		return false, nil, true
	}
	defer cf.Release(entities)

	n := cf.DictionaryGetCount(entities)
	if n == 0 {
		return false, nil, true
	}
	keys := make([]uintptr, n)
	vals := make([]uintptr, n)
	cf.DictionaryGetKeysAndValues(entities, &keys[0], &vals[0])
	for i := range n {
		if !cf.IsDictionary(vals[i]) {
			continue
		}
		if ifn := cf.DictionaryGetValue(vals[i], kSCPropInterfaceName); !cf.IsString(ifn) || !cf.StringsEqual(ifn, ifname) {
			continue
		}
		// The key is State:/Network/Service/<service id>/IPv4.
		parts := strings.Split(cf.GoString(keys[i]), "/")
		if len(parts) < 5 {
			continue
		}
		return true, serviceDNS(store, parts[3]), true
	}
	return false, nil, true
}

// serviceDNS returns the DNS server addresses of the network service id.
func serviceDNS(store uintptr, id string) []string {
	sid := cf.NewString(id)
	if sid == 0 {
		return nil
	}
	defer cf.Release(sid)
	key := scKeyCreateEntity(0, kSCDynamicStoreDomain, sid, kSCEntNetDNS)
	if key == 0 {
		return nil
	}
	defer cf.Release(key)
	dns := scCopyValue(store, key)
	if dns == 0 {
		return nil
	}
	defer cf.Release(dns)
	if !cf.IsDictionary(dns) {
		return nil
	}
	list := cf.DictionaryGetValue(dns, kSCPropNetDNSServers)
	if !cf.IsArray(list) {
		return nil
	}
	var addrs []string
	for i := range cf.ArrayGetCount(list) {
		if a := cf.GoString(cf.ArrayGetValueAtIndex(list, i)); a != "" {
			addrs = append(addrs, a)
		}
	}
	return addrs
}
