// Package network manages the Wi-Fi Access Point (hostapd) and per-client
// MAC address control. On a production Raspberry Pi this calls hostapd_cli.
// In simulator mode it uses FakeNetwork so tests run on any machine.
package network

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
)

// NetworkManager is the interface all AP implementations must satisfy.
// Real: HostapdManager  |  Test/Dev: simulator.FakeNetwork
type NetworkManager interface {
	// KickClient forcibly disconnects a MAC address from the AP.
	// Triggers the phone OS to immediately fall back to cellular data.
	// Called the moment a file upload is safely written to tmpfs.
	KickClient(mac string) error

	// ListClients returns MAC addresses of currently connected clients.
	ListClients() ([]string, error)

	// IsRunning returns true if hostapd is active and accepting connections.
	IsRunning() (bool, error)

	// MACForIP resolves the hardware address of the device that holds the
	// given IP on the AP network. Source of truth in production is the
	// dnsmasq leases file. An error means "could not identify" — callers
	// must reject the action, never guess.
	MACForIP(ip string) (string, error)
}

// DefaultLeasePath is the dnsmasq lease file on Raspberry Pi OS / Debian.
const DefaultLeasePath = "/var/lib/misc/dnsmasq.leases"

// HostapdManager is the production implementation that calls hostapd_cli
// for radio control and reads dnsmasq leases for IP→MAC resolution.
type HostapdManager struct {
	iface     string // Wi-Fi interface, e.g. "wlan0"
	leasePath string // dnsmasq leases file
}

// NewHostapdManager creates a production AP manager for the given interface.
func NewHostapdManager(iface string) *HostapdManager {
	return &HostapdManager{iface: iface, leasePath: DefaultLeasePath}
}

// NewHostapdManagerWithLeaseFile overrides the dnsmasq lease file path
// (distros configure dnsmasq differently).
func NewHostapdManagerWithLeaseFile(iface, leasePath string) *HostapdManager {
	return &HostapdManager{iface: iface, leasePath: leasePath}
}

// MACForIP looks the IP up in the dnsmasq leases file. The file is tiny and
// rewritten by dnsmasq on every lease event, so it is read fresh per call.
func (h *HostapdManager) MACForIP(ip string) (string, error) {
	data, err := os.ReadFile(h.leasePath)
	if err != nil {
		return "", fmt.Errorf("MACForIP: read leases %s: %w", h.leasePath, err)
	}
	leases, err := ParseLeases(data)
	if err != nil {
		return "", fmt.Errorf("MACForIP: parse leases: %w", err)
	}
	mac, ok := leases[ip]
	if !ok {
		return "", fmt.Errorf("MACForIP: no lease for %s", ip)
	}
	return mac, nil
}

// KickClient sends a 802.11 deauthentication frame to the specified MAC.
// The phone OS detects the drop and immediately reconnects to 4G/5G.
func (h *HostapdManager) KickClient(mac string) error {
	if !isValidMAC(mac) {
		return fmt.Errorf("KickClient: invalid MAC address %q", mac)
	}

	cmd := exec.Command("hostapd_cli", "-i", h.iface, "deauthenticate", mac)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("hostapd_cli deauthenticate %s failed: %w (output: %s)", mac, err, out)
	}

	slog.Info("Client kicked from AP — phone will fall back to cellular",
		"mac", mac,
		"iface", h.iface,
	)
	return nil
}

// ListClients returns the MAC addresses of all phones currently connected to the AP.
// Uses `hostapd_cli all_sta` which returns a block per station.
func (h *HostapdManager) ListClients() ([]string, error) {
	out, err := exec.Command("hostapd_cli", "-i", h.iface, "all_sta").Output()
	if err != nil {
		return nil, fmt.Errorf("hostapd_cli all_sta: %w", err)
	}

	var macs []string
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// MAC addresses are the first line of each station block
		if isValidMAC(line) {
			macs = append(macs, line)
		}
	}
	return macs, nil
}

// IsRunning checks whether hostapd is currently active.
func (h *HostapdManager) IsRunning() (bool, error) {
	out, err := exec.Command("hostapd_cli", "-i", h.iface, "status").Output()
	if err != nil {
		return false, nil // hostapd not running or not reachable
	}
	return strings.Contains(string(out), "state=ENABLED"), nil
}

// isValidMAC returns true if s looks like a valid MAC address (XX:XX:XX:XX:XX:XX).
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
