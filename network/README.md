# Network, DNS & Private PKI (`hub/network/`)

Host-level networking and TLS foundation for **`opti-7040f`**:

- **Private DNS:** `dnsmasq` serving **`*.mgt.home`** strictly on `tailscale0` (`100.106.217.111:53`), coexisting cleanly with Fedora's `systemd-resolved` (`127.0.0.53`/`127.0.0.54`).
- **Subnet Failover:** `opti-7040f` advertises **`192.168.0.0/25,192.168.0.128/25`** (wired Gigabit primary, preserving exit node) while **`esp32-s3`** (`100.67.105.91`) keeps **`192.168.0.0/24`** (automatic fallback whenever `opti-7040f` sleeps).
- **Port `:443` Ownership:** Frees `100.106.217.111:443` from `tailscale serve` so `hub` (running as `User=magot` with `AmbientCapabilities=CAP_NET_BIND_SERVICE` via [hub.service](../systemd/hub.service)) binds `:80` and `:443` directly with **zero global sysctl changes**. Podman `filebrowser` stays on `127.0.0.1:8080`, and Samba (`:445`, `:139`) is untouched.
- **Host Firewall:** Assigns `tailscale0` to `firewalld`'s `trusted` zone + permanent `tailscale-to-lan` policy (`trusted` → `FedoraWorkstation`, `ACCEPT`), leaving `enp0s31f6` locked down in `FedoraWorkstation`.
- **Private PKI (`~/.local/share/network/pki/`, `0700`):** ECDSA P-256 Offline Root CA (10 yr, AES-256 encrypted) → Name-Constrained Intermediate CA (5 yr, restricted strictly to `mgt.home` + `100.64.0.0/10` + `192.168.0.0/24` + `127.0.0.0/8`) → 397-day server leaf (`hub.mgt.home`, `*.mgt.home`, `100.106.217.111`, `127.0.0.1`).

---

## Step 1 — Generate the Private PKI (Interactive, Non-Root)

Run this yourself so your Root CA passphrase is never entered in chat:

```sh
cd /home/magot/projects/hub
./dev.sh pki init
```

Creates `~/.local/share/network/pki/` (`0700`):
- `root/mgt-root-ca.key` (`0400`, AES-256 encrypted) — **back up offline and move off `opti-7040f`!**
- `root/mgt-root-ca.crt` (`0644`) & `mgt-root-ca.crt` (`0644`, copy to install on client devices)
- `intermediate/mgt-intermediate-ca.key` (`0600`) & `.crt` (`0644`, Name-Constrained)
- `tls/privkey.pem` (`0600`), `tls/cert.pem` (`0644`), and `tls/fullchain.pem` (`0644`, leaf + intermediate)

Inspect anytime with:
```sh
./dev.sh pki status
```

---

## Step 2 — Apply Host Configuration (Root)

```sh
sudo ./network/apply.sh
```

What it does (idempotent):
1. Installs `/etc/dnsmasq.d/mgt-home.conf`, `/etc/hosts.mgt.home` (preserves edits on re-run unless `--update-hosts`), and `/etc/systemd/system/dnsmasq.service.d/override.conf` (`After=tailscaled.service`). Validates via `dnsmasq --test` and enables/restarts `dnsmasq.service`.
2. Assigns `tailscale0` to `firewalld` `trusted` zone, creates permanent policy `tailscale-to-lan` (`trusted` → `FedoraWorkstation`, `ACCEPT`), and reloads `firewalld`.
3. Copies `~/.local/share/network/pki/mgt-root-ca.crt` to `/etc/pki/ca-trust/source/anchors/` and runs `update-ca-trust extract`.
4. Runs `tailscale set --advertise-exit-node --advertise-routes=192.168.0.0/25,192.168.0.128/25`.
5. Runs `tailscale serve reset` so `100.106.217.111:443` is freed for `hub`. *(Pass `--keep-tailscale-serve` to keep `filebrowser` on `ts.net:443` until Phase 1 is running.)*

---

## Step 3 — Tailscale Admin Console

1. **Approve `/25` Subnet Routes (Longest-Prefix Match Failover):**
   - **Machines → `opti-7040f` → Edit route settings**
   - Toggle ON **`192.168.0.0/25`** and **`192.168.0.128/25`** (keep Exit Node ON) → **Save**.
   - Leave **`esp32-s3`**'s `192.168.0.0/24` enabled as your automatic sleep/off fallback.
2. **Configure Split DNS for `mgt.home`:**
   - **DNS → Nameservers → Add nameserver → Custom…**
   - Nameserver IP: **`100.106.217.111`**
   - Enable **Restrict to domain**: **`mgt.home`**
   - Leave **Override DNS servers** **OFF**.
   - Confirm **`mgt.home`** is listed under **Search Domains**.

*(On NetLock-managed phones, keep NetLock `dns.mode` on `SYSTEM_DEFAULT` or `OFF`, never `LOCKED_HOST`, so Tailscale Split DNS works.)*

---

## Step 4 — Verify

```sh
./dev.sh net-check
```

---

## Step 5 — Offline Root Backup & Client Trust

### Back Up & Move Root Key Offline
```sh
# 1. Copy root/mgt-root-ca.key and mgt-root-ca.crt to encrypted offline storage
# 2. Remove the online key from opti-7040f:
rm -f ~/.local/share/network/pki/root/mgt-root-ca.key
```
*(Leaf renewals only need `intermediate/mgt-intermediate-ca.key`.)*

### Install ONLY `mgt-root-ca.crt` (Public Cert) on Client Devices
- **Windows (`idea-s3`, `opti-7040`):** Double-click `mgt-root-ca.crt` → **Install Certificate…** → **Current User** (or **Local Machine**) → **Place all certificates in the following store** → **Browse…** → **Trusted Root Certification Authorities** → **OK** → **Finish** *(do not use "Automatically select the certificate store")*. Or run in PowerShell:
  ```powershell
  Import-Certificate -FilePath "$env:USERPROFILE\Downloads\mgt-root-ca.crt" -CertStoreLocation Cert:\CurrentUser\Root
  ```
  If Chrome already showed a warning before installing, click **Turn on warnings** in the `Not secure` popup and restart via `chrome://restart`.
- **Samsung One UI Android (`mgt-s23`, `tab-s9`):** **Settings → Security and privacy → More security settings → Install from device storage → CA certificate** → pick `mgt-root-ca.crt`. *(Chrome/PWAs honor user CAs immediately; NetLock `SyncWorker` stays on raw `http://100.106.217.111:8765`.)*
- **Firefox (Desktop):** Set `security.enterprise_roots.enabled = true` in `about:config`, or import under **Settings → Privacy & Security → View Certificates → Authorities → Import**.

---

## Day-2 Operations

```sh
# Add/edit *.mgt.home DNS record
sudo $EDITOR /etc/hosts.mgt.home
sudo systemctl restart dnsmasq

# Renew server leaf cert (works with Root key offline)
./dev.sh pki renew

# Samba over Tailscale
# Windows: \\opti.mgt.home\<share>   Linux/macOS: smb://opti.mgt.home/<share>
```

---

## Rollback

```sh
sudo tailscale serve --bg 8080
sudo tailscale set --advertise-exit-node --advertise-routes=""
sudo systemctl disable --now dnsmasq.service
sudo rm -f /etc/dnsmasq.d/mgt-home.conf /etc/hosts.mgt.home /etc/systemd/system/dnsmasq.service.d/override.conf
sudo systemctl daemon-reload
sudo firewall-cmd --permanent --zone=trusted --remove-interface=tailscale0
sudo firewall-cmd --permanent --delete-policy=tailscale-to-lan
sudo firewall-cmd --reload
sudo rm -f /etc/pki/ca-trust/source/anchors/mgt-root-ca.crt
sudo update-ca-trust extract
```
