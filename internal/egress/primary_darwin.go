package egress

import (
	"fmt"

	"github.com/darinpp/sigsocks/internal/cf"
	"github.com/ebitengine/purego"
)

var (
	scKeyCreateGlobal          func(alloc, domain, entity uintptr) uintptr
	kSCDynamicStoreDomainSetup uintptr
	kSCPropPrimaryInterface    uintptr // kSCDynamicStorePropNetPrimaryInterface
	kSCPropNetServiceOrder     uintptr
)

func init() {
	h := cf.Open(systemConfigurationPath)
	purego.RegisterLibFunc(&scKeyCreateGlobal, h, "SCDynamicStoreKeyCreateNetworkGlobalEntity")
	kSCDynamicStoreDomainSetup = cf.Const(h, "kSCDynamicStoreDomainSetup")
	kSCPropPrimaryInterface = cf.Const(h, "kSCDynamicStorePropNetPrimaryInterface")
	kSCPropNetServiceOrder = cf.Const(h, "kSCPropNetServiceOrder")
}

// primaryInterface returns the interface macOS uses for the internet, or, when
// that is a tunnel, the first connected one outside tunnels in service order.
func primaryInterface() (string, error) {
	s, ok := readNetState()
	if !ok {
		return "", fmt.Errorf("reading the network configuration failed: %w", ErrInterfaceDown)
	}
	return choosePrimary(s, usable)
}

// readNetState reads the primary interfaces, the service order and each
// service's interfaces from the dynamic store. ok is false if it couldn't be
// read.
func readNetState() (s netState, ok bool) {
	name := cf.NewString("sigsocks")
	if name == 0 {
		return s, false
	}
	defer cf.Release(name)
	store := scStoreCreate(0, name, 0, 0)
	if store == 0 {
		return s, false
	}
	defer cf.Release(store)

	for _, entity := range []uintptr{kSCEntNetIPv4, kSCEntNetIPv6} {
		s.primary = append(s.primary, globalString(store, kSCDynamicStoreDomain, entity, kSCPropPrimaryInterface))
	}
	s.order = globalStrings(store, kSCDynamicStoreDomainSetup, kSCEntNetIPv4, kSCPropNetServiceOrder)
	s.ifaces = map[string][]string{}
	for _, id := range s.order {
		for _, entity := range []uintptr{kSCEntNetIPv4, kSCEntNetIPv6} {
			if ifn := serviceInterface(store, id, entity); ifn != "" {
				s.ifaces[id] = append(s.ifaces[id], ifn)
			}
		}
	}
	return s, true
}

// copyDict returns the dictionary stored at key, or 0. The caller releases it.
func copyDict(store, key uintptr) uintptr {
	if key == 0 {
		return 0
	}
	defer cf.Release(key)
	v := scCopyValue(store, key)
	if v != 0 && !cf.IsDictionary(v) {
		cf.Release(v)
		return 0
	}
	return v
}

// globalString returns the string prop of <domain>:/Network/Global/<entity>.
func globalString(store, domain, entity, prop uintptr) string {
	d := copyDict(store, scKeyCreateGlobal(0, domain, entity))
	if d == 0 {
		return ""
	}
	defer cf.Release(d)
	return cf.GoString(cf.DictionaryGetValue(d, prop))
}

// globalStrings returns the string array prop of
// <domain>:/Network/Global/<entity>.
func globalStrings(store, domain, entity, prop uintptr) []string {
	d := copyDict(store, scKeyCreateGlobal(0, domain, entity))
	if d == 0 {
		return nil
	}
	defer cf.Release(d)
	list := cf.DictionaryGetValue(d, prop)
	if !cf.IsArray(list) {
		return nil
	}
	var out []string
	for i := range cf.ArrayGetCount(list) {
		if v := cf.GoString(cf.ArrayGetValueAtIndex(list, i)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// serviceInterface returns the interface State:/Network/Service/<id>/<entity>
// names, or "" if the service isn't connected for that entity.
func serviceInterface(store uintptr, id string, entity uintptr) string {
	sid := cf.NewString(id)
	if sid == 0 {
		return ""
	}
	defer cf.Release(sid)
	d := copyDict(store, scKeyCreateEntity(0, kSCDynamicStoreDomain, sid, entity))
	if d == 0 {
		return ""
	}
	defer cf.Release(d)
	return cf.GoString(cf.DictionaryGetValue(d, kSCPropInterfaceName))
}
