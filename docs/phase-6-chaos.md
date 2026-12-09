# Phase 6: Hardware Bench Testing & Chaos Engineering

**Status:** Not Started  
**Risk Level:** High (real hardware, real failure modes)  
**Estimated Duration:** 5–7 days  
**Goal:** Deploy the full stack on a physical Raspberry Pi with a real IPP Everywhere printer. Execute all chaos scenarios to prove the system is safe for real money.

---

## 6.1 Hardware Bill of Materials

| Component | Specification | Notes |
|---|---|---|
| SBC | Raspberry Pi 4B (4GB RAM) | 4GB recommended; LibreOffice is memory-heavy |
| Storage | Samsung 32GB Endurance MicroSD | Use "Endurance" class — standard cards fail fast on kiosk workloads |
| Printer | Must support IPP Everywhere | Verify at https://www.pwg.org/printers/ before purchase |
| USB Cable | USB-A to USB-B (Printer cable) | For `ipp-usb` connection |
| Power | Official Pi 4 USB-C PSU (5.1V / 3A) | Underpowered PSU causes random reboots |
| Screen | 7" HDMI Touchscreen | For kiosk UI testing |
| UPS / Power Strip | Any with switch | For simulating power cuts in P14 |

---

## 6.2 Raspberry Pi Production Image Setup

### 6.2.1 Base OS & Packages

```bash
# 1. Flash: Raspberry Pi OS Lite 64-bit (Bookworm) — NO desktop
# 2. Enable SSH for headless setup

# 3. After first boot, install all required packages
sudo apt-get update && sudo apt-get install -y \
    golang-go \
    hostapd \
    dnsmasq \
    iptables \
    iptables-persistent \
    cups \
    ipp-usb \
    libreoffice-calc \
    libreoffice-writer \
    libreoffice-impress \
    poppler-utils \        # For pdfinfo (page counting)
    cgroup-tools \
    supervisord

# 4. Enable ipp-usb for driverless USB printing
sudo systemctl enable ipp-usb
sudo systemctl start ipp-usb
```

### 6.2.2 Tmpfs Mount

```bash
# Add to /etc/fstab
tmpfs   /kiosk-tmp  tmpfs   defaults,size=256M,noexec,nosuid,mode=1777   0 0

# Verify after reboot
df -h /kiosk-tmp
```

### 6.2.3 Systemd Service for Go Binary

File: `/etc/systemd/system/kiosk.service`

```ini
[Unit]
Description=Smart Print Kiosk
After=network.target hostapd.service

[Service]
Type=simple
User=kiosk
WorkingDirectory=/opt/kiosk
ExecStart=/opt/kiosk/kiosk-edge --config=/etc/kiosk/config.yaml
Restart=always
RestartSec=3s

# Security hardening
NoNewPrivileges=yes
PrivateTmp=yes                  # Separate /tmp for this service
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=/kiosk-tmp /var/lib/kiosk

# Resource limits
MemoryMax=512M                  # Hard cap on Go process memory
CPUQuota=90%

[Install]
WantedBy=multi-user.target
```

Enable:
```bash
sudo systemctl enable kiosk
sudo systemctl start kiosk
```

### 6.2.4 OTA Update Script

```bash
#!/bin/bash
# /opt/kiosk/update.sh — Called by the Go process when it receives a config.update MQTT message

set -euo pipefail

NEW_BINARY_URL="$1"
EXPECTED_SHA256="$2"
BINARY_PATH="/opt/kiosk/kiosk-edge"
BACKUP_PATH="/opt/kiosk/kiosk-edge.bak"

echo "Downloading new binary..."
wget -O /tmp/kiosk-edge-new "$NEW_BINARY_URL"

echo "Verifying checksum..."
ACTUAL_SHA256=$(sha256sum /tmp/kiosk-edge-new | awk '{print $1}')
if [ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]; then
    echo "CHECKSUM MISMATCH — aborting update"
    rm /tmp/kiosk-edge-new
    exit 1
fi

echo "Backing up current binary..."
cp "$BINARY_PATH" "$BACKUP_PATH"

echo "Installing new binary..."
mv /tmp/kiosk-edge-new "$BINARY_PATH"
chmod +x "$BINARY_PATH"

echo "Restarting kiosk service..."
systemctl restart kiosk

# Wait 10 seconds and verify the new binary started successfully
sleep 10
if ! systemctl is-active --quiet kiosk; then
    echo "ROLLBACK: new binary failed to start, restoring backup"
    cp "$BACKUP_PATH" "$BINARY_PATH"
    systemctl restart kiosk
fi

echo "OTA Update complete"
```

---

## 6.3 Chaos Test Matrix

Each chaos test is run on the physical bench setup. The result is recorded in the table below.

### 6.3.1 Run Environment

```
Pi 4B ←[USB]→ Real Printer
Pi 4B ←[Ethernet]→ Router ←[Internet]→ Cloud Backend (dev server or Compose stack)
iPhone / Android ←[Wi-Fi]→ Pi 4B (hostapd)
```

### 6.3.2 Test Execution Table

| ID | Name | Setup | Inject Fault | Expected Result | Actual Result |
|---|---|---|---|---|---|
| **P01** | Happy path | Normal session | None | COMPLETED, file wiped | |
| **P12** | Paper jam mid-print | Print 10-page doc | Pull paper out on page 5 | IPP detects jam, `SheetsCompleted=5`, ₹ refunded for 5 pages, UI shows empathetic msg | |
| **P13** | Paper out before first page | Paper tray empty | Start print | IPP `media-empty` detected, full refund, UI notifies user | |
| **P14a** | Power cut before ledger write | Payment confirmed | Yank Pi power | On reboot: AWAITING_PAYMENT persists correctly, no double-release | |
| **P14b** | Power cut during printing | Page 3 of 10 printing | Yank Pi power | On reboot: JOB_FAILED, pages billed = whatever printer confirms, remainder credited | |
| **P24** | PDF bomb | Upload 500MB+ PDF | None | `cgroup` kills LibreOffice < 512MB, typed error, tmpfs wiped, kiosk resets | |
| **P25** | User abandons session | Upload complete, QR shown | Don't pay | 10-minute timer triggers EXPIRED, session wiped, kiosk resets | |
| **P15** | Internet cut during payment | QR shown to user | Unplug Pi's Ethernet | User pays via cellular. Pi reconnects Ethernet. MQTT message received, prints normally | |
| **P16** | Link flapping | QR shown | Plug/unplug Ethernet repeatedly | No duplicate effects. Eventually delivers. | |

---

## 6.4 Physical Phone Wi-Fi Tests

### 6.4.1 iOS Captive Portal Compatibility

| iOS Version | Expected Behavior | Observed Behavior |
|---|---|---|
| iOS 17+ | Captive portal popup opens automatically | |
| iOS 16 | Captive portal popup opens automatically | |
| iOS 15 | Should open, may need Safari to be default | |

### 6.4.2 Android Captive Portal Compatibility

| Android Version / Brand | Expected Behavior | Observed Behavior |
|---|---|---|
| Android 13 (Stock Pixel) | System notification "Sign in to Wi-Fi" | |
| Android 13 (Samsung OneUI) | Pop-up browser opens | |
| MIUI 14 (Xiaomi) | May behave differently — test | |
| Android 12 | System notification | |

### 6.4.3 Wi-Fi-to-Cellular Handoff Speed

| Phone Model | Time from MAC kick to cellular data | Threshold |
|---|---|---|
| iPhone 15 | ? | < 5 seconds |
| Pixel 7 | ? | < 5 seconds |
| Samsung S23 | ? | < 5 seconds |

---

## 6.5 Phase 6 Acceptance Criteria

- [ ] All scenarios P01–P28 pass on the physical bench.
- [ ] P12 (paper jam): `job-media-sheets-completed` from IPP matches the physical page count.
- [ ] P14 (power cut): After 10 controlled reboots at different stages, the ledger is always consistent and no job is ever double-released.
- [ ] P24 (PDF bomb): LibreOffice is killed by `cgroup`, `kiosk` service does not crash, next user can upload immediately.
- [ ] Captive portal verified working on at minimum 2 iOS and 2 Android devices.
- [ ] Wi-Fi-to-Cellular handoff completes within 5 seconds on all tested devices.
