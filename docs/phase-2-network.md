# Phase 2: The "Xender" Edge Network

**Status:** ✅ Complete  
**Risk Level:** HIGH — This is the most technically uncertain phase. Tackle it before any Cloud or UI work.  
**Estimated Duration:** 4–6 days  
**Goal:** Prove the offline-first Wi-Fi upload and the graceful Wi-Fi-to-Cellular handoff on a physical Raspberry Pi.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [edge-go/internal/network/hotspot.go](../edge-go/internal/network/hotspot.go) | AP manager (`hostapd_cli`) for MAC eviction |
| [edge-go/internal/network/hotspot_test.go](../edge-go/internal/network/hotspot_test.go) | Tests for MAC eviction and validation |
| [edge-go/internal/network/captive.go](../edge-go/internal/network/captive.go) | HTTP interceptor for captive portal probes (iOS/Android/Windows) |
| [edge-go/internal/network/captive_test.go](../edge-go/internal/network/captive_test.go) | Tests for HTTP probe interception |
| [edge-go/internal/simulator/fake_network.go](../edge-go/internal/simulator/fake_network.go) | In-memory FakeNetwork for unit tests (no Pi required) |
| [edge-go/internal/api/upload.go](../edge-go/internal/api/upload.go) | Captive portal upload API (magic byte validation, tmpfs stream) |
| [edge-go/internal/api/upload_test.go](../edge-go/internal/api/upload_test.go) | Upload tests checking magic bytes, tmpfs logic, and MAC kick trigger |
| [ui-react/phone-ui/src/App.tsx](../ui-react/phone-ui/src/App.tsx) | React App (captive portal UI) with conversion loading states |
| [ui-react/phone-ui/src/App.css](../ui-react/phone-ui/src/App.css) | Premium dark-mode glassmorphism styling |

---

## 2.1 Background & Why This Is High Risk

Modern mobile operating systems (iOS 16+, Android 12+) are aggressive about dropping Wi-Fi networks without internet access. If this phase isn't proven first, the entire Xender-style UX collapses. The goal here is NOT to build the full system — it is to produce a single runnable proof-of-concept on real hardware before writing any business logic.

**The Captive Portal Trick (How It Works):**
1. Your Pi broadcasts a Wi-Fi SSID via `hostapd`.
2. A phone connects and its OS pings a known URL (e.g., `connectivitycheck.gstatic.com` on Android, `captive.apple.com` on iOS).
3. `dnsmasq` intercepts ALL DNS queries and resolves them to the Pi's IP (e.g., `192.168.4.1`).
4. The OS gets back the Pi's IP, tries to load the page, and detects it's not the real internet — triggering a "Sign in to network" popup.
5. That popup displays our upload React app, served directly by the Go HTTP server.

---

## 2.2 Hardware Requirements

| Component | Specification |
|---|---|
| SBC | Raspberry Pi 4 (min 2GB RAM) or Pi 5 |
| Wi-Fi | Pi's built-in Wi-Fi (supports SoftAP). A USB Wi-Fi dongle that supports `AP` mode as backup. |
| OS | Raspberry Pi OS Lite (64-bit, Bookworm). **No desktop environment.** |
| Internet | Separate Ethernet (eth0) for the Pi's own internet access; Wi-Fi (wlan0) reserved exclusively for the kiosk hotspot. |

> **Critical:** If you use Wi-Fi for both AP and internet on the same Pi, you will hit driver limitations. Use **Ethernet for the Pi's internet** and **Wi-Fi for the AP**.

---

## 2.3 System Package Installation

```bash
sudo apt-get update && sudo apt-get install -y \
    hostapd \
    dnsmasq \
    iptables \
    net-tools
```

---

## 2.4 `hostapd` Configuration

File: `/etc/hostapd/hostapd.conf`

```
# Wi-Fi interface
interface=wlan0
driver=nl80211

# SSID
ssid=PrintKiosk_01

# Use 5GHz band for faster uploads
hw_mode=a
channel=36
ieee80211n=1
ieee80211ac=1
wmm_enabled=1

# WPA2 Security
wpa=2
wpa_passphrase=PrintKiosk2026
wpa_key_mgmt=WPA-PSK
rsn_pairwise=CCMP

# Country code — IMPORTANT for regulatory compliance
country_code=IN
```

Enable and start:
```bash
sudo systemctl unmask hostapd
sudo systemctl enable hostapd
sudo systemctl start hostapd
```

---

## 2.5 `dnsmasq` Configuration (DHCP + DNS Spoofing)

File: `/etc/dnsmasq.conf`

```
# Bind ONLY to the AP interface
interface=wlan0
bind-interfaces

# DHCP: Give phones IPs in the 192.168.4.x range
dhcp-range=192.168.4.10,192.168.4.50,255.255.255.0,24h
dhcp-option=3,192.168.4.1     # Default gateway = the Pi
dhcp-option=6,192.168.4.1     # DNS server = the Pi

# THE CAPTIVE PORTAL MAGIC:
# Resolve ALL DNS queries to the Pi's IP address.
# This forces captive portal detection on iOS and Android.
address=/#/192.168.4.1
```

> **Note:** `address=/#/192.168.4.1` is a wildcard that resolves every single domain to `192.168.4.1`. This is intentionally aggressive for the captive portal. All traffic from the phone goes to the Pi.

Set static IP on `wlan0`:
```bash
# /etc/dhcpcd.conf
interface wlan0
    static ip_address=192.168.4.1/24
    nohook wpa_supplicant
```

---

## 2.6 IP Forwarding & Firewall Rules

Allow phones on the hotspot to reach the Pi's own HTTP server but NOT the wider internet (to keep it offline-first):

```bash
# Do NOT enable IP forwarding — phones should not be able to reach eth0's internet.
# The Pi's ethernet is for the Pi's own outbound connections (MQTT, webhooks).
sudo sysctl -w net.ipv4.ip_forward=0

# Redirect ALL HTTP (80) and HTTPS (443) traffic from the wlan0 interface
# to our Go kiosk server running on port 8080
sudo iptables -t nat -A PREROUTING -i wlan0 -p tcp --dport 80 -j REDIRECT --to-port 8080
sudo iptables -t nat -A PREROUTING -i wlan0 -p tcp --dport 443 -j REDIRECT --to-port 8080
```

Save iptables rules to survive reboots:
```bash
sudo apt-get install -y iptables-persistent
sudo netfilter-persistent save
```

---

## 2.7 Go Captive Portal & Network Manager

The Go binary serves two roles simultaneously in separate goroutines:
1. **HTTP Server** — serves the React phone UI to the captive portal.
2. **Network Manager** — manages MAC address eviction from `hostapd`.

File: `edge-go/internal/network/hotspot.go`

```go
package network

import (
    "fmt"
    "log/slog"
    "os/exec"
)

// KickClient forcibly disconnects a phone's MAC address from the hostapd AP.
// This triggers the phone's OS to immediately fall back to cellular data.
// Called the moment a file upload is confirmed safe in tmpfs.
func KickClient(macAddress string) error {
    // hostapd_cli sends a management frame (deauth) to the specified MAC.
    cmd := exec.Command("hostapd_cli", "-i", "wlan0", "deauthenticate", macAddress)
    if out, err := cmd.CombinedOutput(); err != nil {
        return fmt.Errorf("hostapd_cli deauthenticate failed for %s: %w (output: %s)", macAddress, err, out)
    }
    slog.Info("Client kicked from AP", "mac", macAddress)
    return nil
}

// ListClients returns the MAC addresses of all currently connected phones.
func ListClients() ([]string, error) {
    out, err := exec.Command("hostapd_cli", "-i", "wlan0", "all_sta").Output()
    if err != nil {
        return nil, fmt.Errorf("hostapd_cli all_sta failed: %w", err)
    }
    // Parse MAC addresses from the output
    // Format is: one MAC per group, the first line of each group is the MAC.
    var macs []string
    // ... (parsing logic)
    return macs, nil
}
```

File: `edge-go/internal/api/captive.go`

```go
package api

import (
    "net/http"
)

// CaptivePortalHandler serves the phone upload UI.
// The OS's captive portal popup will load this page.
func CaptivePortalHandler(w http.ResponseWriter, r *http.Request) {
    // Detect captive portal probe requests (Apple, Google) and respond
    // with a redirect to ensure the OS shows the popup.
    userAgent := r.Header.Get("User-Agent")
    if isCaptiveProbe(r, userAgent) {
        // Return 302 redirect to the actual upload page.
        // This is the signal that confirms captive portal to the OS.
        http.Redirect(w, r, "http://192.168.4.1:8080/upload", http.StatusFound)
        return
    }
    // Serve the React phone UI
    http.ServeFile(w, r, "./ui-react/phone-ui/dist/index.html")
}

// isCaptiveProbe detects known captive portal check URLs from iOS and Android.
func isCaptiveProbe(r *http.Request, ua string) bool {
    probeHosts := []string{
        "captive.apple.com",
        "www.apple.com",
        "connectivitycheck.gstatic.com",
        "www.msftncsi.com",
        "detectportal.firefox.com",
    }
    for _, host := range probeHosts {
        if r.Host == host {
            return true
        }
    }
    return false
}
```

---

## 2.8 The Upload Flow (Sequence)

```
Phone                     Pi (dnsmasq)         Pi (Go Server)
  |                           |                      |
  | -- WiFi Connect --------> | 
  |                           | DHCP → 192.168.4.20  |
  | <-- IP Assigned --------- |                      |
  |                           |                      |
  | -- DNS: captive.apple.com |                      |
  |    → 192.168.4.1 <------- |                      |
  | -- HTTP GET 192.168.4.1   |                      |
  |    :8080/ ---------------------------------->     |
  |                           |          302 Redirect |
  | <-- Captive Portal Popup shown by OS              |
  |                           |                      |
  | -- User selects file --------------------------------->
  |    POST /session/file (multipart stream)          |
  |                           |         File -> tmpfs |
  |                           |         Upload Done   |
  | <-- 200 OK (MAC eviction triggered in background) |
  |                           |                      |
  | -- hostapd_cli deauth 11:22:33:44:55:66 -------> OS
  | Phone OS detects WiFi dropped
  | Phone falls back to 4G/5G ✓
```

---

## 2.9 Simulator for Development (Non-Pi)

To develop this without a Pi, create a `FakeNetwork` struct that mocks the hostapd calls:

File: `edge-go/internal/simulator/fake_network.go`

```go
package simulator

import "log/slog"

// FakeNetwork implements the same interface as the real network manager
// but writes to logs instead of calling hostapd_cli.
// Used in all unit tests and during development on a non-Pi machine.
type FakeNetwork struct{}

func (f *FakeNetwork) KickClient(mac string) error {
    slog.Info("[FAKE] Would kick client from AP", "mac", mac)
    return nil
}

func (f *FakeNetwork) ListClients() ([]string, error) {
    return []string{"AA:BB:CC:DD:EE:FF"}, nil // Fake a connected client
}
```

---

## 2.10 Phase 2 Acceptance Criteria

- [ ] Pi boots, `wlan0` is at `192.168.4.1`, `hostapd` is running.
- [ ] An iPhone connects to `PrintKiosk_01` and immediately sees a "Sign in to network" popup.
- [ ] An Android phone connects to `PrintKiosk_01` and immediately sees a captive portal notification.
- [ ] The popup displays a simple "Hello World" page served by the Go binary.
- [ ] A file can be uploaded through the browser popup and received by the Go server.
- [ ] After upload, calling `KickClient()` with the phone's MAC causes the phone to drop the Wi-Fi and revert to cellular data within **< 5 seconds**.
- [ ] All behavior is reproducible via `FakeNetwork` in unit tests (no Pi required).
