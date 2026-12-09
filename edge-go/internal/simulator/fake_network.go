// Package simulator provides injectable fake implementations of hardware
// interfaces. Used in all unit tests and when running with --mode=simulator
// (no Raspberry Pi required).
package simulator

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sync"
)

// FakeNetwork implements network.NetworkManager without calling hostapd_cli.
// All state is in-memory. Thread-safe.
type FakeNetwork struct {
	mu       sync.Mutex
	clients  map[string]bool   // mac → connected
	ipToMac  map[string]string // ip → mac (leases)
	kicked   []string          // log of kicked MACs (for test assertions)
	running  bool
	strictIP bool // when true, MACForIP fails for unknown IPs instead of auto-learning
}

// NewFakeNetwork creates a FakeNetwork with the AP "running" by default.
// IP resolution is LENIENT by default (unknown IPs auto-learn a stable
// pseudo-MAC) so simulator/E2E flows work without dnsmasq. Tests that
// exercise the DEV_UNIDENTIFIED path call SetStrictIPResolution.
func NewFakeNetwork() *FakeNetwork {
	return &FakeNetwork{
		clients: make(map[string]bool),
		ipToMac: make(map[string]string),
		running: true,
	}
}

// SetStrictIPResolution makes MACForIP fail for unknown IPs (mirrors
// production dnsmasq behavior where no lease = no device).
func (f *FakeNetwork) SetStrictIPResolution() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.strictIP = true
}

// AddConnectedClient simulates a phone connecting to the AP.
// Used in tests to set up initial state.
func (f *FakeNetwork) AddConnectedClient(mac string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clients[mac] = true
}

// AddConnectedClientWithIP simulates a phone connecting and receiving a
// DHCP lease — the simulator equivalent of a dnsmasq lease line.
func (f *FakeNetwork) AddConnectedClientWithIP(mac, ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clients[mac] = true
	f.ipToMac[ip] = mac
}

// MACForIP resolves a device by IP. Unknown IPs are auto-learned with a
// deterministic locally-administered MAC (02:…) so the simulator stays
// usable without a lease source; strict mode errors instead.
func (f *FakeNetwork) MACForIP(ip string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if mac, ok := f.ipToMac[ip]; ok {
		return mac, nil
	}
	if f.strictIP {
		return "", fmt.Errorf("FakeNetwork.MACForIP: no lease for %s (strict mode)", ip)
	}

	// Lenient: derive a stable pseudo-MAC from the IP.
	sum := sha256.Sum256([]byte("kiosk-sim:" + ip))
	mac := fmt.Sprintf("02:%02X:%02X:%02X:%02X:%02X", sum[0], sum[1], sum[2], sum[3], sum[4])
	f.ipToMac[ip] = mac
	f.clients[mac] = true
	slog.Info("[FAKE] Auto-learned device lease", "ip", ip, "mac", mac)
	return mac, nil
}

// KickClient simulates removing a phone from the AP.
// Returns error if the MAC is invalid (mirrors production behaviour).
func (f *FakeNetwork) KickClient(mac string) error {
	if !isValidMAC(mac) {
		return fmt.Errorf("FakeNetwork.KickClient: invalid MAC address %q", mac)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.clients, mac)
	f.kicked = append(f.kicked, mac)

	slog.Info("[FAKE] Client kicked from AP — would send 802.11 deauth in production",
		"mac", mac,
	)
	return nil
}

// ListClients returns all currently simulated connected clients.
func (f *FakeNetwork) ListClients() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	macs := make([]string, 0, len(f.clients))
	for mac := range f.clients {
		macs = append(macs, mac)
	}
	return macs, nil
}

// IsRunning always returns true for the fake.
func (f *FakeNetwork) IsRunning() (bool, error) {
	return f.running, nil
}

// KickedClients returns all MACs that were evicted. Used in test assertions.
func (f *FakeNetwork) KickedClients() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]string, len(f.kicked))
	copy(result, f.kicked)
	return result
}

// WasKicked returns true if the given MAC was evicted at least once.
func (f *FakeNetwork) WasKicked(mac string) bool {
	for _, k := range f.KickedClients() {
		if k == mac {
			return true
		}
	}
	return false
}

// isValidMAC mirrors the production validation logic.
func isValidMAC(s string) bool {
	if len(s) != 17 {
		return false
	}
	for i, c := range s {
		if i%3 == 2 {
			if c != ':' {
				return false
			}
		} else {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}
