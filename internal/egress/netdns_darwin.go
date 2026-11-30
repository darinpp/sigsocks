package egress

/*
#cgo LDFLAGS: -framework SystemConfiguration -framework CoreFoundation
#include <stdlib.h>
#include <string.h>
#include <SystemConfiguration/SystemConfiguration.h>

// Writes the DNS servers of the network service on ifname to out, one per line,
// returning 1 if found, 0 if not and -1 on error.
static int sigsocks_network_dns(const char *ifname, char *out, size_t outlen) {
	out[0] = 0;
	SCDynamicStoreRef store = SCDynamicStoreCreate(NULL, CFSTR("sigsocks"), NULL, NULL);
	if (!store) return -1;
	CFStringRef name = CFStringCreateWithCString(NULL, ifname, kCFStringEncodingUTF8);
	CFStringRef p4 = SCDynamicStoreKeyCreateNetworkServiceEntity(NULL, kSCDynamicStoreDomainState, kSCCompAnyRegex, kSCEntNetIPv4);
	CFStringRef p6 = SCDynamicStoreKeyCreateNetworkServiceEntity(NULL, kSCDynamicStoreDomainState, kSCCompAnyRegex, kSCEntNetIPv6);
	const void *pats[] = { p4, p6 };
	CFArrayRef patterns = CFArrayCreate(NULL, pats, 2, &kCFTypeArrayCallBacks);
	CFDictionaryRef entities = SCDynamicStoreCopyMultiple(store, NULL, patterns);
	int found = 0;
	if (entities && name) {
		CFIndex n = CFDictionaryGetCount(entities);
		const void **keys = malloc(n * sizeof(void *));
		const void **vals = malloc(n * sizeof(void *));
		CFDictionaryGetKeysAndValues(entities, keys, vals);
		for (CFIndex i = 0; i < n && !found; i++) {
			if (CFGetTypeID(vals[i]) != CFDictionaryGetTypeID()) continue;
			CFTypeRef ifn = CFDictionaryGetValue((CFDictionaryRef)vals[i], kSCPropInterfaceName);
			if (!ifn || CFGetTypeID(ifn) != CFStringGetTypeID() || CFStringCompare((CFStringRef)ifn, name, 0) != kCFCompareEqualTo) continue;
			// Key: State:/Network/Service/<service id>/IPv4
			CFArrayRef parts = CFStringCreateArrayBySeparatingStrings(NULL, (CFStringRef)keys[i], CFSTR("/"));
			if (parts && CFArrayGetCount(parts) >= 5) {
				found = 1;
				CFStringRef sid = CFArrayGetValueAtIndex(parts, 3);
				CFStringRef dnsKey = SCDynamicStoreKeyCreateNetworkServiceEntity(NULL, kSCDynamicStoreDomainState, sid, kSCEntNetDNS);
				CFPropertyListRef dns = SCDynamicStoreCopyValue(store, dnsKey);
				if (dns && CFGetTypeID(dns) == CFDictionaryGetTypeID()) {
					CFTypeRef addrs = CFDictionaryGetValue((CFDictionaryRef)dns, kSCPropNetDNSServerAddresses);
					if (addrs && CFGetTypeID(addrs) == CFArrayGetTypeID()) {
						for (CFIndex j = 0; j < CFArrayGetCount((CFArrayRef)addrs); j++) {
							CFTypeRef a = CFArrayGetValueAtIndex((CFArrayRef)addrs, j);
							char buf[128];
							if (CFGetTypeID(a) != CFStringGetTypeID() ||
							    !CFStringGetCString((CFStringRef)a, buf, sizeof(buf), kCFStringEncodingUTF8)) continue;
							if (strlen(out) + strlen(buf) + 2 > outlen) break;
							strcat(out, buf);
							strcat(out, "\n");
						}
					}
				}
				if (dns) CFRelease(dns);
				CFRelease(dnsKey);
			}
			if (parts) CFRelease(parts);
		}
		free(keys);
		free(vals);
	}
	if (entities) CFRelease(entities);
	CFRelease(patterns);
	CFRelease(p4);
	CFRelease(p6);
	if (name) CFRelease(name);
	CFRelease(store);
	return found;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

// networkDNS returns the DNS servers that the network on iface provides, as
// host:port.
func networkDNS(iface string) ([]string, error) {
	name := C.CString(iface)
	defer C.free(unsafe.Pointer(name))
	var buf [4096]C.char
	switch C.sigsocks_network_dns(name, &buf[0], C.size_t(len(buf))) {
	case -1:
		return nil, errors.New("reading the network configuration failed")
	case 0:
		return nil, fmt.Errorf("%s is not connected to a network", iface)
	}
	servers := parseServers(C.GoString(&buf[0]), iface)
	if len(servers) == 0 {
		return nil, fmt.Errorf("the network on %s provided no DNS servers", iface)
	}
	return servers, nil
}
