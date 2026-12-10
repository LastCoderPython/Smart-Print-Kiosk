# Production Deployment Runbook (Oracle Cloud Free Tier)

Target: one **Oracle Always Free `VM.Standard.E2.1.Micro`** (AMD x86_64,
1/8 OCPU, **1 GB RAM**; 2 per tenancy) running the full cloud stack with
mutual-TLS MQTT, HTTPS via Caddy, and nightly Postgres backups.

> Why E2.1.Micro works: the whole stack idles at ~500 MB. The one hard rule
> for a 1 GB box: **never compile Go on the VM** — the CI-built GHCR image
> is pulled instead. If you later want the bigger A1 (4 core / 24 GB) free
> shape, everything here works unchanged.

## Memory budget (1 GB + 2 GB swap)

| Component | RSS |
|---|---|
| kernel + dockerd | ~300 MB |
| Postgres (tuned: 64 MB buffers, 20 conns) | ~100 MB |
| cloud (Go) | ~60 MB |
| Caddy | ~30 MB |
| Mosquitto | ~15 MB |
| **Total** | **~500 MB** ✅ |

## 1. Create the VM (Oracle console, ~10 min)

- **Signup:** oracle.com/cloud/free-tier. Card for verification, ₹0 charge.
  Home region is permanent — pick `ap-mumbai-1` / `ap-hyderabad-1`.
- **Instance:** Image **Ubuntu 24.04** → Shape **VM.Standard.E2.1.Micro**
  (x86; usually available even when A1 shows "out of capacity") → paste your
  SSH public key.
- **Networking (Security List ingress):**
  - `22/tcp` from *your IP only*
  - `443/tcp` from `0.0.0.0/0` (HTTPS — webhooks + intents)
  - `8883/tcp` from `0.0.0.0/0` (MQTT over mutual TLS)
- Note the **public IP**.

## 2. First login: the Oracle firewall gotcha (MANDATORY on 1 GB)

Oracle's Ubuntu images ship **iptables rules that block everything but SSH**,
*in addition to* the cloud Security List. Open both or nothing works:

```bash
ssh ubuntu@<IP>
sudo iptables -F
sudo netfilter-persistent save
```

**Swap is not optional on a 1 GB VM** — image pulls and Postgres restarts
will OOM without it:

```bash
sudo fallocate -l 2G /swapfile && sudo chmod 600 /swapfile
sudo mkswap /swapfile && sudo swapon /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
```

Install Docker:

```bash
curl -fsSL https://get.docker.com | sudo sh
sudo usermod -aG docker $USER   # re-login afterwards
```

## 3. DNS

Free option: **DuckDNS** (duckdns.org) — create a subdomain (e.g.
`printkiosk.duckdns.org`), point it at the instance IP. Caddy gets automatic
Let's Encrypt certs for it. A real domain works identically.

## 4. Make the CI image pullable

CI (on every push to `main`) builds `ghcr.io/lastcoderpython/kiosk-cloud` for
`linux/amd64` and `linux/arm64`. Packages pushed from a **private repo are
private by default** — do ONE of:

- **Simplest:** GitHub → your profile → *Packages* → `kiosk-cloud` →
  *Package settings* → Change visibility → **Public** (the image contains no
  secrets), or
- On the VM: `docker login ghcr.io` with a read-scoped PAT.

Check the repo's **Actions** tab is green first — no green run, no image.

## 5. Deploy the stack

```bash
git clone https://github.com/LastCoderPython/Smart-Print-Kiosk.git print-kiosk
cd print-kiosk/infra/production

cp .env.production.example .env
# Edit .env: domain, POSTGRES_PASSWORD, keys (see the file's comments)

# Generate the MQTT PKI (CA + broker cert + client certs for cloud & K001)
bash pki/gen-pki.sh $(grep CADDY_DOMAIN .env | cut -d= -f2)

docker compose up -d      # pulls the CI image — no compiling on the VM
```

`ENV=production` means every dev fallback (dev signing key, dev API keys,
dev MQTT password) **refuses to start** — if something boots, it's real.

## 5. Verify

```bash
# Containers healthy
docker compose ps

# Public HTTPS through Caddy
curl https://<domain>/health

# MQTT mutual TLS from the VM (kiosk identity)
mosquitto_pub -h <domain> -p 8883 --cafile pki/certs/ca.crt \
  --cert pki/certs/K001.crt --key pki/certs/K001.key -t kiosk/K001/test -m ok
#   (apt install mosquitto-clients if needed)

# Ledger-grade check: run the verify-kiosk skill from the dev machine with
# the edge's MQTT_URL and CLOUD_API_URL pointed at the VPS.
```

## 6. Backups (cron)

```bash
crontab -e
# add:
0 2 * * *  /home/ubuntu/print-kiosk/infra/production/backup.sh
```

Backups land in `infra/production/backups/` (14-day retention). Copy them
off the VM periodically — a free-tier VM is not a backup strategy.

## 7. What runs where

| Port | Service | Who connects |
|---|---|---|
| 443 | Caddy → cloud | Razorpay webhooks, kiosks (intents), admin |
| 8883 | Mosquitto mTLS | kiosks (subscribe), cloud (publish, in-cluster) |
| 5432 | Postgres (internal only) | cloud |
| 22 | sshd | you |

## Costs

VM: ₹0 (Always Free, E2.1.Micro — 2 per tenancy). Domain: ₹0 (DuckDNS) or
~₹300–800/yr. Total fixed pilot cost: **₹0–800/month**. The only real risk:
free-tier capacity reclamation — keep backups and the deploy takes ~10
minutes to rebuild.
