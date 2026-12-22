#!/bin/bash
set -e

# ==============================================================================
# Smart Print Kiosk - Raspberry Pi Provisioning Script
# OS: Raspberry Pi OS Lite (64-bit) / Debian Bookworm
# ==============================================================================

echo "Starting Kiosk Provisioning..."

# 1. Update OS & Install Core Dependencies
sudo apt-get update && sudo apt-get upgrade -y
sudo apt-get install -y \
    hostapd \
    dnsmasq \
    iptables \
    cups \
    cups-ipp-utils \
    printer-driver-all \
    libreoffice-core \
    libreoffice-writer \
    libreoffice-calc \
    libreoffice-impress \
    systemd-container \
    chromium-browser \
    xserver-xorg \
    x11-xserver-utils \
    xinit \
    openbox

# 2. Configure CUPS (IPP Everywhere)
sudo usermod -a -G lpadmin $USER
sudo cupsctl --remote-admin --remote-any --share-printers
sudo systemctl enable cups
sudo systemctl restart cups

# 3. Setup Tmpfs for Secure File Storage
if ! grep -q "/kiosk-tmp" /etc/fstab; then
    echo "tmpfs /kiosk-tmp tmpfs defaults,size=256M,noexec,nosuid 0 0" | sudo tee -a /etc/fstab
fi
sudo mkdir -p /kiosk-tmp
sudo mount -a

# 4. Copy Systemd Services
sudo cp systemd/kiosk-edge.service /etc/systemd/system/
sudo cp systemd/kiosk-ui.service /etc/systemd/system/

sudo systemctl daemon-reload
sudo systemctl enable kiosk-edge.service
sudo systemctl enable kiosk-ui.service

# 5. Network Hardening (iptables)
# Allow loopback (localhost)
sudo iptables -A INPUT -i lo -j ACCEPT
# Allow HTTP (Captive Portal & Uploads) on Wi-Fi interface (wlan0)
sudo iptables -A INPUT -i wlan0 -p tcp --dport 80 -j ACCEPT
# Drop all other inbound traffic on wlan0 (SSH etc must use ethernet)
sudo iptables -A INPUT -i wlan0 -j DROP

# Save iptables
sudo apt-get install -y iptables-persistent
sudo netfilter-persistent save

echo "Provisioning complete! Please reboot the Pi."
