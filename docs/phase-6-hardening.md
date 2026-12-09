# Phase 6: Production Hardening

**Status:** ✅ Complete  
**Risk Level:** Low  
**Estimated Duration:** 1 day  
**Goal:** Prepare the Raspberry Pi for physical deployment by configuring the OS, network security, and robust service managers.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [infra/pi/install.sh](../infra/pi/install.sh) | The primary bash script to provision a fresh Raspberry Pi OS Lite instance. Installs CUPS, LibreOffice, Chromium, and network utilities. |
| [infra/pi/systemd/kiosk-edge.service](../infra/pi/systemd/kiosk-edge.service) | Systemd unit file for the Go Edge backend. Enforces `MemoryMax=300M` to protect the OS from memory leaks. |
| [infra/pi/systemd/kiosk-ui.service](../infra/pi/systemd/kiosk-ui.service) | Systemd unit file that launches Chromium in `--kiosk` (fullscreen) mode, pointing to the local React server. Disables error dialogs and crash bubbles. |

---

## 6.1 Operating System Configuration

We use **Raspberry Pi OS Lite (64-bit)** as the base to minimize overhead (no default desktop environment).
The `install.sh` script installs only what is necessary:
- `hostapd` and `dnsmasq` for the "Xender" offline Wi-Fi network.
- `cups` and `printer-driver-all` for IPP Driverless printing.
- `libreoffice-core` for document conversion.
- `openbox` and `chromium-browser` to display the React UI on the physical HDMI screen.

### The Tmpfs Security Boundary
The script automatically modifies `/etc/fstab` to mount `/kiosk-tmp` as a `tmpfs` (RAM disk) with `noexec,nosuid` flags. 
1. **Wear Leveling:** Uploaded PDFs never touch the SD card, preventing card burnout.
2. **Security:** Uploaded files cannot be executed.
3. **Privacy:** Pulling the power cord instantly destroys all uploaded customer documents.

---

## 6.2 Service Reliability (Systemd)

We rely on `systemd` to ensure the kiosk always recovers from crashes.

### Edge Backend (`kiosk-edge.service`)
- **Auto-restart:** If the Go process crashes, it restarts after 3 seconds (`Restart=always`).
- **Memory Limits:** We use Systemd cgroups (`MemoryHigh=250M`, `MemoryMax=300M`) to hard-cap the Go process. If it exceeds 300MB, the Linux OOM killer terminates it instead of letting the entire Pi freeze. 

### Kiosk UI (`kiosk-ui.service`)
- **Fullscreen Kiosk:** Chromium is launched with `--kiosk --incognito`.
- **Anti-Burn-In:** The X server is configured to disable screen blanking and DPMS (`xset s off`), ensuring the UI is always visible.
- **Crash Recovery:** Chromium's crash restore dialogs are disabled via `--noerrdialogs --disable-infobars`.

---

## 6.3 Network Hardening (iptables)

The Edge Pi is a public-facing Wi-Fi access point. It must be locked down.
The `install.sh` configures `iptables` to:
1. **Allow** Port 80 (HTTP) on the `wlan0` interface for captive portal and file uploads.
2. **Drop** all other inbound traffic on `wlan0` (e.g., SSH, Port 631 for CUPS, Port 8081 for internal UI APIs).
3. **Allow** everything on `lo` (localhost) so internal services can communicate.

This guarantees that a student connected to the kiosk's Wi-Fi cannot SSH into the Pi or send arbitrary commands to the printer.
