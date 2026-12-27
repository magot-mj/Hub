# Hub — Personal Control Room (`hub.mgt.home`)

**Hub** is a zero-dependency Go control room and single web entry point (`https://hub.mgt.home`) for monitoring, controlling, and orchestrating autonomous devices, embedded hardware projects, Linux services, and standalone apps on `opti-7040f`.

It follows the same engineering style as [NetLock](../android-projects/netlock): Go standard library only, atomic local JSON state under `~/.local/share/hub/`, triple listeners with 3-tier Tailscale/loopback/cookie auth, append-only `audit.jsonl`, and an embedded calm dark vanilla HTML/CSS/ES-module PWA shell (`//go:embed`).

## Core Invariants

1. **Autonomous-First:** Every subsystem works 100% without Hub (e.g., NetLock via CLI + direct phone sync; an RGB strip MCU via physical knobs/buttons; PipeWire via local OS controls).
2. **Modules Own Their State:** Modules are always the sole source of truth for live state and may change it locally at any time. Hub only caches live state in memory and requests changes through each module's exposed API.
3. **Bidirectional Fault Isolation:** Stopping or crashing Hub never affects any subsystem. If one, some, or **all** modules are offline or crashed, Hub stays responsive and displays them cleanly as offline.
4. **Zero Peer-to-Peer Coupling:** Modules never talk directly to each other; all cross-module coordination (scenes, schedules, event rules) lives in Hub.
5. **Single Web Entry:** Hub terminates HTTPS directly on `100.106.217.111:443` (`https://hub.mgt.home`) as `User=magot` with `AmbientCapabilities=CAP_NET_BIND_SERVICE` ([systemd/hub.service](systemd/hub.service)), preserving TCP `RemoteAddr` for 3-tier auth with zero reverse-proxy spoofing risk and zero global sysctl changes.

## Documentation

- **[System Design & Contracts](docs/DESIGN.md)** — Complete architecture, `network/` setup, module registry, Class A & Class B contracts, automation engine, 3-tier auth, PWA shell, Go package layout, and pre-implementation test plan.
- **[Network, DNS & Private PKI Runbook](network/README.md)** — Setup, activation, verification, client Root CA installation, Day-2 operations, and rollback for `dnsmasq` (`mgt.home`), Tailscale Split DNS + `/25`+`/25` subnet failover, `firewalld`, and the Offline Root + Name-Constrained Intermediate CA (`~/.local/share/network/pki/`).
- **[Roadmap](docs/ROADMAP.md)** — Phased build plan from Phase 0 through Phase 4.

## Project Layout

```text
hub/
├── .gitignore
├── README.md
├── dev.sh                 # Unified developer & operator script
├── docs/
│   ├── DESIGN.md          # Complete architecture, contracts & test plan
│   └── ROADMAP.md         # Phased roadmap (Phases 0–4)
├── network/               # Host DNS, firewall, Tailscale & Private PKI
│   ├── README.md
│   ├── dns/
│   │   ├── mgt-home.conf  # -> /etc/dnsmasq.d/mgt-home.conf
│   │   └── hosts          # -> /etc/hosts.mgt.home
│   ├── pki.sh             # init | renew | status (~/.local/share/network/pki/)
│   ├── apply.sh           # sudo ./network/apply.sh
│   └── check.sh           # non-destructive verification
├── systemd/
│   └── hub.service        # User=magot + AmbientCapabilities=CAP_NET_BIND_SERVICE
└── server/                # Go module (Phase 1+, matching netlock/server/)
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

## `./dev.sh` Commands

```sh
./dev.sh pki [init|renew|status]  # Manage ~/.local/share/network/pki/
./dev.sh net-check                # Run non-destructive network & PKI checks
./dev.sh net-status               # Print PKI status + network checks
./dev.sh test                     # (Phase 1+) Go vet/race tests in server/
./dev.sh build                    # (Phase 1+) Build ~/.local/bin/hub
./dev.sh deploy                   # (Phase 1+) Build & restart hub.service
./dev.sh status                   # (Phase 1+) hub.service & hub ctl status
```
