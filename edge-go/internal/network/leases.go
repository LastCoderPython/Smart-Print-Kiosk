// Package network — dnsmasq lease-file parsing.
//
// The leases file is the canonical IP↔MAC mapping on a hostapd+dnsmasq AP:
// dnsmasq writes one line per DHCP lease. Each phone on the kiosk Wi-Fi has
// a unique IP, so looking up the uploader's source IP identifies exactly the
// phone that should be evicted (multi-phone isolation).
//
// Format (dnsmasq.leases): <expiry> <MAC> <IP> <hostname|*> <client-id|*>
package network

import (
	"fmt"
	"net"
	"strings"
)

// ParseLeases parses dnsmasq lease-file contents into an IP → MAC map.
// Any malformed line is an error: eviction decisions must never guess.
func ParseLeases(data []byte) (map[string]string, error) {
	leases := make(map[string]string)
	for lineNo, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("leases: line %d: expected >= 3 fields, got %d: %q", lineNo+1, len(fields), line)
		}
		mac, ip := fields[1], fields[2]
		if !looksLikeMAC(mac) {
			return nil, fmt.Errorf("leases: line %d: bad MAC %q", lineNo+1, mac)
		}
		if net.ParseIP(ip) == nil {
			return nil, fmt.Errorf("leases: line %d: bad IP %q", lineNo+1, ip)
		}
		leases[ip] = mac
	}
	return leases, nil
}

func looksLikeMAC(s string) bool {
	if len(s) != 17 {
		return false
	}
	for i, c := range s {
		if i%3 == 2 {
			if c != ':' {
				return false
			}
		} else if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
