# Hub — Personal Control Room (`hub.mgt.home`)

**Hub** (`v0.2.0`) is a zero-dependency Go control room and single web entry point (`https://hub.mgt.home`) for monitoring, controlling, and orchestrating autonomous devices, embedded hardware projects, Linux services, and standalone apps on `opti-7040f`.

It follows the same engineering style as [NetLock](../android-projects/netlock): Go standard library only, atomic local JSON state under `~/.local/share/hub/`, triple listeners with 3-tier Tailscale/loopback/cookie auth, append-only `audit.jsonl`, and an embedded calm dark vanilla HTML/CSS/ES-module PWA shell (`//go:embed`).

## Core Invariants

1. **Autonomous-First:** Every subsystem works 100% without Hub (e.g., NetLock via CLI + direct phone sync; the ESP32-S3 RGB strip controller via IR remote or direct HTTP/Tailscale; `vitals` via local collectors).
2. **Modules Own Their State:** Modules are always the sole source of truth for live state and may change it locally at any time. Hub only caches live state in memory and requests changes through each module's exposed API.
3. **Bidirectional Fault Isolation:** Stopping or crashing Hub never affects any subsystem. If one, some, or **all** modules are offline or crashed, Hub stays responsive and displays them cleanly as offline.
4. **Zero Peer-to-Peer Coupling:** Modules never talk directly to each other; all cross-module coordination (scenes, schedules, event rules) lives in Hub.
5. **Single Web Entry:** Hub terminates HTTPS directly on `100.106.217.111:443` (`https://hub.mgt.home`, plus vhosts like `files.mgt.home` and `opti.mgt.home`) as `User=magot` with `AmbientCapabilities=CAP_NET_BIND_SERVICE` ([systemd/hub.service](systemd/hub.service)), preserving TCP `RemoteAddr` for 3-tier auth with zero reverse-proxy spoofing risk and zero global sysctl changes.

## Active Modules & Integrations

- **Room Lights (`rgb-wol`)** — Direct Class A ESP32-S3 NimBLE GATT + MicroLink Tailscale module (`http://rgb.mgt.home` / `/home/magot/projects/rgb-wol`) with grouped mode pills (`Static | Fade | Pulse | Strobe | Jump`), perceptual gamma 2.2 color control, and `/wol` Wake-on-LAN.
- **Files (`files`)** — Rootless Podman FileBrowser Quantum (`127.0.0.1:8080`, Class B `iframe` tab + `https://files.mgt.home` vhost).
- **Vitals (`vitals`)** — Pluggable Class A passive telemetry sidecar (`server/cmd/vitals`, `127.0.0.1:8766`) with `collectors/` (`storage`, `cert`, `backup`, `host`) plus zero-code-change drop-in `probes.d/*.json` probes, `config.json` auto-init (`~/.local/share/vitals/`), and `SIGHUP` reload.
- **NetLock (`netlock`)** — Class B native `esmodule` mount (`127.0.0.1:8765`, `v2.2.0`) plus read-only summary (`mode` [`Unlocked | Freeze | Lock | Focus | Blackout`], auto-hiding `Quick Lock` / `Queue`, `Devices`, `Schedules`, `Groups`, plus hidden `internet_blocked` / `suspend_active` for event rules) and tighten-only Class A facade (`/hub/*`) exposing first-level `all.*` and `<groupId>.*` actions (`lock`, `focus`, `blackout`, `freeze`, `suspend`, `restrict`).

## Documentation

- **[System Design & Contracts](docs/DESIGN.md)** — Complete architecture, `network/` setup, module registry, Class A & Class B contracts, automation engine, 3-tier auth, PWA shell, Go package layout, and test contracts.
- **[Network, DNS & Private PKI Runbook](network/README.md)** — Setup, activation, verification, client Root CA installation, Day-2 operations, and rollback for `dnsmasq` (`mgt.home`), Tailscale Split DNS + `/25`+`/25` subnet failover, `firewalld`, and the Offline Root + Name-Constrained Intermediate CA (`~/.local/share/network/pki/`).
- **[Roadmap](docs/ROADMAP.md)** — Shipped phases (`v0.1.0`–`v0.2.0`) and planned follow-ups.

## Project Layout

```text
hub/
├── .gitignore
├── README.md
├── dev.sh                 # Unified developer & operator script
├── scripts/
│   └── pre-push           # Tracked local pre-push hook (secret guard + existing tests)
├── docs/
│   ├── DESIGN.md          # Complete architecture, contracts & test plan
│   └── ROADMAP.md         # Phased roadmap (Phases 0–4 shipped)
├── network/               # Host DNS, firewall, Tailscale & Private PKI
│   ├── README.md
│   ├── dns/
│   │   ├── mgt-home.conf  # -> /etc/dnsmasq.d/mgt-home.conf
│   │   └── hosts          # -> /etc/hosts.mgt.home
│   ├── pki.sh             # init | renew | status (~/.local/share/network/pki/)
│   ├── apply.sh           # sudo ./network/apply.sh
│   └── check.sh           # non-destructive verification
├── systemd/
│   ├── hub.service        # Hardened User=magot + AmbientCapabilities=CAP_NET_BIND_SERVICE
│   └── vitals.service     # Class A passive telemetry sidecar (127.0.0.1:8766)
├── bin/                   # Gitignored build staging (hub, vitals)
└── server/                # Zero-dependency Go module (hub/server)
    ├── cmd/
    │   ├── hub/           # `hub serve` | `hub password set` | `hub ctl ...` | `hub version`
    │   └── vitals/        # Pluggable Class A passive telemetry sidecar + collectors/
    └── internal/
        ├── api/           # server.go, module_handlers.go, automation_handlers.go, proxy_handlers.go
        ├── auth/
        ├── automation/
        ├── broker/
        ├── cli/
        ├── model/
        ├── registry/
        ├── store/         # .bak recovery + 5 MB audit.jsonl rotation & gzip archive
        └── web/static/    # 7 flat ES modules (state, dom, api, view-overview, view-automations, view-module, app)
```

## Quickstart (Host Network & PKI)

1. Generate the private PKI (you enter the encrypted Root CA passphrase interactively):
   ```sh
   ./dev.sh pki init
   ```
2. Apply host configuration (`dnsmasq`, `firewalld`, system CA trust, Tailscale `/25` routes, and free `:443`):
   ```sh
   sudo ./network/apply.sh
   ```
3. In the Tailscale Admin Console, approve `opti-7040f`'s `192.168.0.0/25` and `192.168.0.128/25` subnet routes and add Split DNS `mgt.home` → `100.106.217.111`.
4. Verify everything end to end:
   ```sh
   ./dev.sh net-check
   ```

See [network/README.md](network/README.md) for client certificate installation (Windows, Android, Firefox), offline Root backup, and rollback.

## `./dev.sh` & CLI Commands

```sh
./dev.sh pki [init|renew|status]  # Manage ~/.local/share/network/pki/
./dev.sh net-check                # Run non-destructive network & PKI checks
./dev.sh net-status               # Print PKI status + network checks
./dev.sh test                     # Go vet/race tests + JS module check in server/
./dev.sh build                    # Build hub/bin/hub and hub/bin/vitals
./dev.sh deploy-vitals            # Install & restart vitals user service
./dev.sh deploy                   # Build, install /usr/local/bin/hub + hardened hub.service + vitals
./dev.sh backup                   # Tar ~/.local/share/hub -> /mnt/data/backup/hub/ (keep 14, archive older to /mnt/data/archive/)
./dev.sh install-hooks            # Symlink scripts/pre-push to .git/hooks/pre-push
./dev.sh status                   # hub.service, SHA-256 drift check & hub ctl status
```

Key `hub` CLI commands:

```sh
hub password set                              # Interactive no-echo admin password setup
hub ctl status                                # Modules, online state, and active scenes
hub ctl reload                                # Reload modules.d/, automations.json, ui.json
hub ctl module list | add <id> --url ... | rm <id>
hub ctl set <module.entity> <value>           # Send rw command
hub ctl trigger <module.entity>               # Fire wo trigger
hub ctl scene list | run <id> | cancel <id> | cancel-all
hub ctl audit [--tail 20]
```
