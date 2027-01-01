# Hub Control Room — System Design & Contracts

**Status:** Finalized & Closed (`v0.2.0` — Phases 0–4 shipped, 2026-12-31)  
**Project Path:** `/home/magot/projects/hub` *(symlinked at `/home/magot/projects/antigravity/hub`)*  
**Binary:** `/usr/local/bin/hub` (staged in `hub/bin/hub` by `./dev.sh build`, installed by `./dev.sh deploy`; single binary on `$PATH`) (`hub serve` | `hub password set` | `hub ctl ...` | `hub version`)  
**Hub Runtime Data Dir:** `~/.local/share/hub/` (`0700`, files `0600`)  
**PKI Runtime Dir:** `~/.local/share/network/pki/` (`0700`, keys `0400`/`0600`)  
**Language & Stack:** Go (standard library only — zero third-party dependencies) + embedded vanilla HTML/CSS/ES modules (`//go:embed`)
**Naming Convention:** `Id` word casing (never `ID`) across Go structs, JSON, and companion projects.

---

## 1. System Role & Core Invariants

Hub is a **spine + narrow contract** personal control room serving as the single web entry point (`https://hub.mgt.home`) for room hardware, embedded projects, Linux services, automations, and standalone sovereign apps.

1. **Autonomous-First:** Every subsystem must operate 100% independently without Hub.
   - Example: **NetLock** continues enforcing policies, syncing phones on `:8765`, and accepting `netlock ctl` commands even when Hub is stopped.
   - Example: A **Triones/HappyLighting RGB strip** daemon or MCU works autonomously via local controls/CLI even when Hub is offline.
2. **Modules Own Their State:** Each module is the sole source of truth for its live state and reserves the right to mutate it locally without Hub permission (reporting updates afterward). Hub never overwrites domain internals; it requests changes solely via the module's exposed API (`POST /command` for Class A, `/api/apps/{id}/*` for Class B).
3. **Bidirectional Fault Isolation:**
   - Hub down/crashed → every module continues operating normally.
   - One, some, or **all** modules offline/crashed → Hub remains fast, responsive, and cleanly renders them as `Offline` (never hanging or aborting unrelated requests/scenes).
4. **Zero Peer-to-Peer Coupling:** Modules never import, discover, or call one another directly. All cross-module orchestration (scenes, schedules, event rules) lives exclusively in Hub.
5. **Single Web Entry & Direct TLS:** Hub terminates HTTPS directly on `100.106.217.111:443` without an external reverse proxy in front, preserving direct TCP `RemoteAddr` for unspoofable 3-tier authentication.

---

## 2. Host Network, DNS & Private PKI (`hub/network/`)

### Host Network Facts (`opti-7040f`)
- **Tailscale:** `tailscale0` — `100.106.217.111/32` (`fd7a:115c:a1e0::7935:d972/128`), offers exit node.
- **LAN:** `enp0s31f6` — `192.168.0.104/24` (firewalld zone `FedoraWorkstation`).
- **Low-power peer `esp32-s3`:** `100.67.105.91`, advertises `192.168.0.0/24`, provides Wake-on-LAN (`esp32s3-wol-relay`).
- **Existing services:**
  - `netlock` (`127.0.0.1:8765`, `100.106.217.111:8765`)
  - Rootless Podman `filebrowser` (`0.0.0.0:8080->80/tcp`, previously exposed via `tailscale serve` on `:443`)
  - Samba (`:445`, `:139`), SSH (`:22`), RDP (`:3389`), Cockpit (`:9090`)
  - `systemd-resolved` (`127.0.0.53:53`, `127.0.0.54:53`)

### Settled Host & Network Decisions

1. **Private Domain & DNS (`dnsmasq` on `opti-7040f`):**
   - Domain: **`mgt.home`** served strictly on `tailscale0` (`100.106.217.111:53`) via `dnsmasq` with `bind-dynamic`, `interface=tailscale0`, `except-interface=lo`, `no-dhcp-interface=tailscale0`, `local=/mgt.home/`, `domain=mgt.home`, `expand-hosts`, `no-hosts`, `no-resolv`, `bogus-priv`, `domain-needed`, and `addn-hosts=/etc/hosts.mgt.home`.
   - `systemd-resolved` remains untouched on `127.0.0.53`/`127.0.0.54`.
   - Tailscale Split DNS routes **`mgt.home` → `100.106.217.111`** (keeping normal internet DNS fast and unaffected even if `opti-7040f` is offline).
   - Initial records:
     - `hub.mgt.home`, `opti.mgt.home` (Samba/SSH alias), `files.mgt.home`, `netlock.mgt.home` → `100.106.217.111` (preserves `tailscaled whois` peer identity and keeps direct LAN peer-to-peer speed at home).
     - `esp-wol.mgt.home` → `100.67.105.91`.
     - `rgb.mgt.home` → `100.118.239.60` (ESP32-S3 Room RGB strip controller running MicroLink Tailscale).
     - LAN-only hardware records (e.g., `192.168.0.x`) are added as commented templates and routed via the subnet router.

2. **Subnet Routing Failover (Longest-Prefix Match):**
   - `opti-7040f` advertises `192.168.0.0/25,192.168.0.128/25` (preserving `--advertise-exit-node`).
   - `esp32-s3` continues advertising `192.168.0.0/24`.
   - Because `/25` is more specific than `/24` in standard IP routing, wired Gigabit `opti-7040f` carries 100% of remote LAN traffic whenever it is awake, and traffic automatically falls back to `esp32-s3` whenever `opti-7040f` sleeps or powers off.

3. **Port `:443` Ownership & `filebrowser`:**
   - Retire `tailscale serve` (`tailscale serve reset`) so Hub owns `100.106.217.111:443` (`https://hub.mgt.home`).
   - Samba (`:445`, `:139`) does not clash with `:53`, `:80`, `:443`, or `:8760`.
   - Rootless Podman `filebrowser` (`127.0.0.1:8080`) integrates into Hub as a **Class B `iframe` tab (`Files`)** and optionally via host-header routing (`https://files.mgt.home` → `127.0.0.1:8080`) on the same `:443` listener.

4. **Privileged Port Binding & Hardening (`systemd/hub.service` — Option B, Least Privilege):**
   - Instead of lowering the global `net.ipv4.ip_unprivileged_port_start` sysctl, Hub runs as a `systemd` system unit (`/etc/systemd/system/hub.service`) with `User=magot`, `Group=magot`, `AmbientCapabilities=CAP_NET_BIND_SERVICE`, `CapabilityBoundingSet=CAP_NET_BIND_SERVICE`, `NoNewPrivileges=true`, plus sandboxing directives (`ProtectSystem=strict`, `ProtectHome=tmpfs`, `BindReadOnlyPaths=~/.local/share/network/pki`, `BindPaths=~/.local/share/hub`, `ReadWritePaths=-/mnt/data/archive`, `PrivateTmp`, `PrivateDevices`, `ProtectKernelTunables`, `ProtectKernelModules`, `ProtectControlGroups`, `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`, `RestrictNamespaces`, `LockPersonality`, `MemoryMax=256M`).
   - **Zero global kernel side effects**, never runs as root, and survives every `go build` without re-running `setcap`. The leading `-` on `-/mnt/data/archive` ensures Hub still starts cleanly before `/mnt/data/archive` is provisioned.

5. **Firewall (`firewalld`):**
   - Assign `tailscale0` to the **`trusted`** zone (`--permanent`) and add permanent policy **`tailscale-to-lan`** (`ingress-zone=trusted`, `egress-zone=FedoraWorkstation`, `target=ACCEPT`).
   - *Why:* Every packet arriving on `tailscale0` is already authenticated by WireGuard inside your private Tailnet. This cleanly allows DNS (`:53`), Hub (`:80/:443`), NetLock (`:8765`), Samba (`:445`), SSH/RDP/Cockpit, and `/25` subnet/exit-node forwarding without fragile per-port churn, while `enp0s31f6` remains locked down in `FedoraWorkstation` (ports `1..1024` rejected from raw LAN).

6. **Private PKI (`~/.local/share/network/pki/`, `0700`):**
   - **Offline Root CA:** ECDSA P-256, 3650 days (10 yr), `CA:true, pathlen:1`, AES-256 encrypted private key (interactive passphrase; never stored in repo or plaintext). Backed up and moved offline after signing the intermediate.
   - **Name-Constrained Intermediate CA:** ECDSA P-256, 1825 days (5 yr), `CA:true, pathlen:0`, **`nameConstraints = critical, permitted;DNS:mgt.home, permitted;IP:100.64.0.0/255.192.0.0, permitted;IP:192.168.0.0/255.255.255.0, permitted;IP:127.0.0.0/255.0.0.0`**.
     - *Note:* In X.509/Go `crypto/x509`, `DNS:mgt.home` permits both `mgt.home` and subdomains (`*.mgt.home`). Verified with both OpenSSL and Go `crypto/x509`.
   - **Server Leaf:** ECDSA P-256, 397 days, `CA:false`, `serverAuth`, SANs `DNS:hub.mgt.home, DNS:*.mgt.home, IP:100.106.217.111, IP:127.0.0.1`. Renewed using **only** the Intermediate CA via `./dev.sh pki renew`.

7. **NetLock Decoupling:**
   - Android `SyncWorker` stays pointed at raw Tailscale IP `http://100.106.217.111:8765` (already WireGuard-encrypted) so expired TLS certs or DNS downtime can never break phone lock sync.
   - Keep NetLock `dns.mode` on `SYSTEM_DEFAULT` (or `OFF`) on phones that need `*.mgt.home` (forcing a public DoT `LOCKED_HOST` bypasses Tailscale Split DNS).

---

## 3. Repository & Runtime Disk Layout

### Repository (`/home/magot/projects/hub/`)
```text
hub/
├── .gitignore
├── README.md
├── dev.sh
├── docs/
│   ├── DESIGN.md
│   └── ROADMAP.md
├── network/
│   ├── README.md
│   ├── dns/
│   │   ├── mgt-home.conf
│   │   └── hosts
│   ├── pki.sh
│   ├── apply.sh
│   └── check.sh
├── systemd/
│   ├── hub.service
│   └── vitals.service
├── scripts/
│   └── pre-push                # Local pre-push hook (secret guard + existing tests)
├── bin/                        # Gitignored staging (hub, vitals)
└── server/                     # Zero-dependency Go module (hub/server)
    ├── go.mod
    ├── cmd/
    │   ├── hub/main.go         # `hub serve` | `hub password set` | `hub ctl ...` | `hub version`
    │   └── vitals/             # Pluggable Class A passive telemetry sidecar + collectors/{storage,cert,backup,host,probes}.go
    └── internal/
        ├── model/
        ├── auth/
        ├── store/              # .bak recovery + 5 MB audit.jsonl rotation & gzip archive
        ├── registry/
        ├── automation/
        ├── broker/
        ├── api/                # server.go, module_handlers.go, automation_handlers.go, proxy_handlers.go
        ├── web/static/         # 7 flat ES modules (state, dom, api, view-overview, view-automations, view-module, app)
        └── cli/
```

### Runtime State
- **`~/.local/share/hub/`** (`0700`, files `0600`):
  - `config.json` — listeners, TLS cert/key paths (pointing at `~/.local/share/network/pki/tls/{fullchain,privkey}.pem`), `adminToken`, `passwordHash`, `trustedAdminNodes`, IANA `timezone`, optional vhost proxy map (e.g., `files.mgt.home` → `127.0.0.1:8080`).
  - `modules.d/*.json` — one small drop-in file per registered module (unified source of truth for CLI, Web UI "Probe & Add", and script installs).
  - `automations.json` — scenes, time schedules, and event rules.
  - `ui.json` — optional Hub-side grouping/order/label overrides (so module manifests don't need editing to tidy up the Overview).
  - `audit.jsonl` — append-only JSON Lines log for commands, scene/schedule/rule runs, module changes, and auth events. Rotates at `5 MB` (keeping `.1` and `.2` hot) and gzips `.2` atomically to `<archiveDir>/audit/hub-audit-<UTC>.jsonl.gz` (`--archive-dir`, default `/mnt/data/archive/hub/audit/`, falling back to `<dataDir>/audit-archive/`).
  - `config.json`, `automations.json`, and `ui.json` keep write-before-rename `.bak` snapshots with automatic recovery on parse failure (returning the original error if `.bak` is missing or corrupt). `./dev.sh backup` snapshots `~/.local/share/hub` to `/mnt/data/backup/hub/` (keeps newest `14`, moving older backups to `/mnt/data/archive/hub/backups/`).
- **`~/.local/share/network/pki/`** (`0700`, keys `0400`/`0600`):
  - `root/`, `intermediate/`, `tls/`, public `mgt-root-ca.crt`.

---

## 4. Module Registry (`modules.d/`)

Every module is explicitly registered so crashed/unplugged modules visibly display as `Offline` and unknown LAN devices cannot auto-register.

`~/.local/share/hub/modules.d/<id>.json`:
```json
{
  "id": "desk-rgb",
  "class": "device",
  "endpoint": "http://192.168.0.42:8080",
  "enabled": true,
  "pollSec": 10,
  "bearerToken": ""
}
```
- `endpoint` supports `http://host:port` or `unix:///path/to.sock`.
- `bearerToken` is optional (for LAN-reachable modules like ESP32s; local `127.0.0.1` / `0600` Unix sockets need none).
- **3 ways to manage (all write the same `modules.d/<id>.json` files):**
  1. CLI: `hub ctl module add <id> --url <endpoint>` / `rm` / `list` / `reload`.
  2. Web UI (`System → Modules`): paste URL/socket → **Probe** (`GET /manifest` preview) → **Add**.
  3. Direct drop-in file + `hub ctl reload` (or `SIGHUP`).
- **Fault isolation:** A malformed `modules.d/<id>.json` records an error strictly for `<id>` and never prevents Hub or other modules from loading.

---

## 5. Class A Wire Contract (Device / Service Modules)

Transport: **HTTP/JSON** over `127.0.0.1`, Unix socket, or LAN.  
Fail-fast timeouts: **`1.5s` connect/dial**, **`3s` request**.

### Mandatory Endpoints
1. **`GET /manifest`** — declares metadata, default category `group`, and entities:
   ```json
   {
     "id": "desk-rgb",
     "name": "Desk RGB Strip",
     "group": "Lighting",
     "entities": [
       { "id": "power", "label": "Power", "type": "bool", "access": "rw", "prominence": "header" },
       { "id": "brightness", "label": "Brightness", "type": "number", "access": "rw", "prominence": "primary", "min": 0, "max": 100, "step": 1, "unit": "%" },
       { "id": "color", "label": "Color", "type": "string", "access": "rw", "prominence": "primary", "format": "color", "visibleWhen": { "entity": "mode", "eq": "static" } },
       { "id": "mode", "label": "Mode", "type": "enum", "access": "rw", "prominence": "secondary", "options": [{"value": "static", "label": "Static"}, {"value": "rainbow", "label": "Rainbow"}] },
       { "id": "speed", "label": "Speed", "type": "number", "access": "rw", "prominence": "secondary", "min": 1, "max": 255, "visibleWhen": { "entity": "mode", "neq": "static" } }
     ]
   }
   ```
2. **`GET /state`** — returns authoritative values:
   ```json
   {
     "values": { "power": true, "brightness": 45, "color": "#ff7b29", "mode": "static", "speed": 10 },
     "updatedAtMs": 1798340000000
   }
   ```
3. **`POST /command`** — requests a mutation or trigger:
   - Request: `{ "entity": "brightness", "value": 45, "actor": "hub:ts:idea-s3" }` *(omit `value` for `trigger`)*
   - Response: `{ "ok": true, "outcome": "applied", "reason": "", "state": { "values": { ... }, "updatedAtMs": ... } }`
   - `outcome`: `"applied" | "queued" | "rejected"` (so modules retain full authority over interlocks or delays).

### Optional Live Stream
4. **`GET /events`** (SSE) — pushes `event: state` with `data: { "values": { ... }, "updatedAtMs": ... }` for instant updates (e.g., physical knob turn or BLE notification). On `404` or disconnect, Hub automatically falls back to polling `GET /state` every `pollSec` while retrying SSE with backoff.

### Generic Entity Schema (`<moduleId>.<entityId>`)
Fundamental data types are kept strictly minimal and domain-agnostic; visual presentation is controlled via optional hints (always falling back cleanly to the base type's default renderer):

- **Dotted `entityId`s (v0.2.0):** `entityId` supports 1–5 dot-separated segments (`≤ 128` chars total), allowing hierarchical namespaces (e.g. `default.lock`, `all.focus`, `default.suspend`) without bloating the top-level entity list. Optional `pathLabels` supplies human-friendly display labels per segment for progressive drill-down pickers.
- **Periodic manifest refresh (v0.2.0):** Registry refreshes manifests every `60s` (`DefaultManifestRefresh`) on poll ticks so dynamic entity changes (such as newly created NetLock groups or newly reported installed apps) appear automatically without restarting Hub.

| `type` | Wire Value | `access` | `ro` Default UI | `rw` / `wo` Default UI | Optional `widget` / `format` Hints |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `bool` | `true \| false` | `ro \| rw` | Status dot / text | Toggle switch | `badge` (`tone: ok\|warn\|danger`) |
| `number` | `float64` (opt. `min`, `max`, `step`, `unit`, `precision`) | `ro \| rw` | Numeric readout | Slider (if `min`+`max`) or numeric input | `value`, `bar`, `sparkline`, `stepper` |
| `enum` | `string` (closed `options: [{value,label,group?,color?,tone?}]`) | `ro \| rw` | Pill / label | Grouped expanding pills (`group`) or segmented/dropdown | `badge` |
| `string` | `string` (opt. `pattern`, `maxLen`, `options?`) | `ro \| rw` | Text / mono readout | Text input (with `allowCustom` autocomplete when `options` provided) | `color` (`#rrggbb`), `code`, `log` |
| `trigger` | *(none)* | `wo` | — | Button (opt. `confirm`, `tone`) — value box hidden in Automations | — |

**Hierarchy & clutter control (declarative, zero custom JS):**
- `prominence`: `"header"` (max 1 slot beside module title) | `"primary"` (1–3 directly on Overview card face) | `"secondary"` (default; tucked inside 1-tap expand/detail drawer) | `"hidden"` (omitted from Overview card, exposed in Automations/CLI — used for NetLock tighten-only action entities).
- `visibleWhen`: `{ "entity": "<id>", "eq" | "neq": <val> }` hides irrelevant controls automatically.
- `group`: default category hint (`Apps`, `Room`, `System`, etc.); overridable in Hub's `ui.json`.

### Live Class A Modules
1. **Room Lights (`rgb-wol` — Direct ESP32-S3 Firmware, `/home/magot/projects/rgb-wol`):**
   Replaces the planned host-side `trionesd` daemon (`opti-7040f` has no Bluetooth adapter). Pure C ESP-IDF v6.1 firmware on an ESP32-S3 N16R8 speaks unbonded NimBLE GATT directly to the KSIPZE/Triones strip (`QHM-*`), connects over Wi-Fi + MicroLink Tailscale (`rgb.mgt.home`), applies perceptual gamma 2.2 LUT correction, and serves `/hub/{manifest,state,command}` + `/wol`:
   - `power` (`bool`, `rw`, `header`)
   - `mode` (`enum`, `rw`, `primary` — grouped expanding pills: `Static | Fade | Pulse | Strobe | Jump` with per-option color hints)
   - `color` (`string`, `rw`, `primary`, `format: "color"`, `visibleWhen: mode == static`)
   - `brightness` (`number`, `rw`, `primary`, `0–100 %`, `visibleWhen: mode == static`)
   - `speed` (`number`, `rw`, `primary`, `1–100 %`, `visibleWhen: mode != static`)
   - `ble_connected` (`bool`, `ro`, `secondary`)
   - `release_ble` (`trigger`, `wo`, `secondary` — disconnects for 5 minutes so the phone app can connect if needed)
   - `wake_opti` (`trigger`, `wo`, `secondary` — sends WoL magic packet to `opti-7040f`)
2. **Vitals (`vitals`, `server/cmd/vitals`):**
   Runs on `127.0.0.1:8766` (`systemd/vitals.service`) as a passive telemetry/read-only collector with pluggable collectors under `server/cmd/vitals/collectors/` (`storage`, `cert`, `backup`, `host`) plus zero-code-change drop-in `probes.d/*.json` loaders under `~/.local/share/vitals/`. Auto-initializes `~/.local/share/vitals/config.json` (defaulting to `/home/magot/.local/share/network/pki/tls/cert.pem`) and reloads config/probes on `SIGHUP`. Podman `filebrowser` (`:8080`), the `Files` iframe tab, and `files.mgt.home` remain unchanged.
3. **NetLock Class A Facade (`http://127.0.0.1:8765/hub`):**
   Read-only overview metrics (`mode` [`Unlocked | Freeze | Lock | Focus | Blackout`], auto-hiding `Quick Lock` / `kill_switch_min_left` and `Queue` / `pending_total` when `0`, `devices_total`, secondary `active_schedules` / `groups_total`, plus `hidden` `internet_blocked` / `suspend_active` for Hub event rules; no `header` entity so Hub shows `[Open]`) plus `hidden` tighten-only automation entities scoped at first-level `<groupId>.*` and `all.*`: `lock` (internet lock, `Essential` on), `focus` (internet lock + `Suspend`, `Essential` on), `blackout` (internet lock + `Suspend`, `Essential` off), `freeze` (`Suspend` only, internet stays on), `suspend` (adds to lock-time extra `Suspend` list), and `restrict` (subtracts from device-local `Essential` internet allowlist during internet locks). App autocomplete options come from device heartbeats (falling back to global installed apps for groups without a reporting device yet).

---

## 6. Class B Contract (Sovereign App Modules)

Used for rich standalone applications (e.g., **NetLock**, Podman **`filebrowser`**).

```json
{
  "id": "netlock",
  "class": "app",
  "name": "NetLock",
  "endpoint": "http://127.0.0.1:8765",
  "uiMode": "esmodule",
  "uiEntry": "/api/apps/netlock/assets/app.js",
  "classAEndpoint": "http://127.0.0.1:8765/hub",
  "enabled": true
}
```
- **API Proxy:** Hub authenticates first, strips any client-supplied actor headers, injects verified `X-Hub-Actor` / `X-NetLock-Actor` (e.g., `hub:web@localhost`, `hub:ts:idea-s3`, `hub:web:100.108.84.113`), and reverse-proxies `/api/apps/{id}/*` to `endpoint` via stdlib `httputil.ReverseProxy` (`FlushInterval: -1` for SSE).
- **UI Mounting (both supported):**
  - `esmodule`: mounts inside Hub DOM container via `mount(el, { apiBase, embedded, toast })` / `unmount()` sharing CSS tokens and shell (for **NetLock** in Phase 4, while keeping NetLock's standalone `127.0.0.1:8765` dashboard intact).
  - `iframe`: same-origin `<iframe src="/api/apps/{id}/">` for zero-modification integration (e.g., **`filebrowser`** or future standalone tools).
- **Optional Class A Facade (`classAEndpoint`):** Lets a sovereign app voluntarily expose read-only summary metrics and safe actions (e.g., NetLock immediate tightenings) to Hub's Overview and Automations without weakening its own invariants or delay queues.

---

## 7. Automation Engine (Pure, Deterministic, Injected Clock)

Three v1 building blocks (all persisted in `automations.json`, logged to `audit.jsonl`):

1. **Scenes (with Timed Sequences & Templates):**
   - Ordered list of steps: each step sets either `{ "target": "<module>.<entity>", "value": <val>, "delayMs": 0 }` or `{ "sceneId": "<id>", "delayMs": 0 }`.
   - Referenced scenes/templates are recursively flattened at run time (outer `delayMs` adds onto the inner scene's first flattened step); validation enforces cycle detection and a maximum nesting depth of `8`.
   - `template: true` hides a scene from Overview and rejects direct manual runs (`ErrSceneIsTemplate` / `400 Bad Request`), while allowing it to be embedded as a step or targeted by Schedules and Rules.
   - Stateless one-shot execution (never fights subsequent physical knob changes).
   - **Cancellable / superseding:** Starting a conflicting/new run of the same scene (or calling cancel) cancels pending delayed steps cleanly.
   - **Partial-failure resilience:** An offline or rejecting module never aborts the remaining steps.
2. **Time Schedules:**
   - Point-in-time trigger: `days` (`Mon–Sun`), `time` (`HH:MM`), IANA timezone (default from `config.json`), target scene or command, `enabled`.
   - **Skip missed runs:** After Hub restart or host sleep/downtime, past scheduled times are skipped (never fired unexpectedly at 03:00).
   - Solar triggers (sunrise/sunset) are intentionally excluded from Hub core (can be handled externally via a tiny script if ever needed).
3. **Event Rules:**
   - Flat declarative shape: `WHEN <entity op value> [FOR <duration>] [IF <guards>] [COOLDOWN <duration>] THEN <scene | commands>`.
   - **Edge-triggered:** Fires only on false→true transition, never repeatedly while steady.
   - `forDuration` debounces/holds state (resets on flap).
   - `IF` guards support entity comparisons **and** time-of-day windows (including midnight-spanning ranges like `22:00..06:00`).
   - `cooldown` prevents chatter/re-trigger storms (e.g., room-entry evening scene triggers once per 30 min).

---

## 8. Authentication, Listeners & Security

### Listeners
- `100.106.217.111:443` — Primary HTTPS UI & API (`~/.local/share/network/pki/tls/{fullchain,privkey}.pem`).
- `100.106.217.111:80` — HTTP `301`/`308` redirect to `https://hub.mgt.home`.
- `127.0.0.1:8760` — Plain HTTP local listener for `hub ctl` and emergency local fallback (even if TLS cert expires).

### 3-Tier Admin Auth (Admin-Only in v1)
1. **Tier 1 — Loopback (`127.0.0.1` / `::1`):** Passwordless local admin.
2. **Tier 2 — Trusted Tailnet Nodes (`tailscaled` Unix socket `whois`):** Passwordless admin for explicitly configured node names (e.g., `idea-s3`).
3. **Tier 3 — Other Tailnet Devices (e.g., `mgt-s23`, `tab-s9`):** Salted password login (brute-force rate limited) → long-lived `HttpOnly; Secure; SameSite=Strict` session cookie (with explicit Sign Out) + same-origin CSRF check on mutations.
4. **LAN / Unknown Peers:** Immediately rejected with `403 Forbidden`.

---

## 9. Calm Dark PWA Shell & Live Updates

- **Design Tokens:** Reuses NetLock's muted slate palette (`--bg: #111317`, `--surface: #181b21`, `--surface-hi: #212630`, `--outline: #2c3340`, `--text: #e6e9ef`, `--text-muted: #939cad`, `--accent: #9bb0d4`, `--danger: #d08c8c`, system sans + monospace numbers).
- **Navigation:** Slim top bar on desktop (`Overview | Automations | <Class B Apps> | System`); slim top bar + thumb-friendly bottom bar on phone PWA.
- **Overview Layout:** Compact top Scenes strip (1-tap pills) → responsive grouped card grid (1 col phone, 2–3 cols desktop). Offline modules render dimmed with a quiet `Offline` pill (controls disabled). Error/rejection/queued-only toasts (non-distracting, no noisy "Success!" popups).
- **Automations UI (v0.2.0):** Blank defaults for new steps, relative step delays (`delayMs`), live SSE scene progress + per-scene `Cancel` and global `Cancel all`, and a **1-box progressive drill-down picker** (`buildDrilldownBox`) supporting dotted entities, grouped enum submenus, `allowCustom` string autocomplete (e.g., NetLock app names), and hiding the Value box for `trigger` entities.
- **Slider Pacing:** Live slider drags throttle/debounce ~80–100 ms to avoid flooding constrained links like BLE.
- **Live SSE (`GET /api/events`):** Initial `snapshot` event (manifests, cached states, online statuses, scenes) followed by incremental `state`, `module_status`, and `scene_run` deltas.
- **Sparkline Ring Buffer:** In-memory fixed-capacity rolling buffer per numeric `ro` entity (e.g., last 1–2 hours) inside `registry` — zero database or disk overhead.

---

## 10. Go Package Structure, Public Interfaces & Test Contracts

### Packages (`server/internal/`)
- `model` — Pure structs & JSON wire DTOs (`Manifest`, `Entity`, `State`, `CommandRequest`, `CommandResult`, `ModuleConfig`, `Scene`, `Schedule`, `Rule`, `AuditEvent`).
- `auth` — `Guard` interface (3-tier auth, `whois`, salted password hashing, sessions, rate limiter, CSRF, `ActorLabel`).
- `store` — `Store` interface (`LoadConfig`, `LoadModules` returning valid modules + per-file errors, `SaveModule`, `DeleteModule`, `LoadAutomations`, `SaveAutomations`, `LoadUI`, `SaveUI`, `AppendAudit`, `ReadAuditTail`) + atomic write/fsync/rename JSON implementation.
- `registry` — `Registry` interface (loads `modules.d/`, probes manifests, maintains fail-fast HTTP/Unix clients, manages SSE `/events` + poll fallback, in-memory state cache, sparkline ring buffer, dispatches commands).
- `automation` — `Engine` interface (pure deterministic evaluator with injected clock: timed scene runner with cancel/supersede, schedule ticker, edge-triggered event rule evaluator).
- `broker` — `Broker` interface (fan-out SSE event bus for browser clients).
- `api` — Triple-listener `net/http` server, REST endpoints, `/api/events`, Class B proxy with actor injection, optional vhost routing (`files.mgt.home`), static web mounting.
- `web` — `//go:embed static/*` handler with strict MIME types (`.html`, `.css`, `.js`, `.svg`, `.png`, `.webmanifest`) and security headers (`nosniff`, `CSP`, `Referrer-Policy`).
- `cli` — `hub ctl` HTTP client (`status`, `reload`, `module add|rm|list`, `set`, `trigger`, `scene run`, `audit`).

### Pre-Implementation Test Contract
Tests must be written against these contracts *before* implementing each package:
- **`internal/auth`:** Tier 1 loopback / Tier 2 trusted `whois` / Tier 3 password session / LAN `403`; brute-force rate limit; CSRF rejection on cross-origin mutation; `HttpOnly; Secure; SameSite=Strict` cookie flags; verified `ActorLabel` formatting.
- **`internal/store`:** Atomic write/rename (`0600` files, `0700` dir); `modules.d/` fault isolation (1 corrupt JSON file does not block other modules); `audit.jsonl` append + tail ordering.
- **`internal/registry`:** Dead/hanging module fails fast (`Offline`) without blocking healthy modules or Hub; `/events` SSE live update + reconnect; automatic poll fallback on `404`; sparkline ring-buffer capacity cap; Unix socket + HTTP + optional outbound `bearerToken`; command outcome preservation (`applied | queued | rejected | offline`).
- **`internal/automation` (injected clock):** Parallel & delayed scene steps; cancelling/superseding an active timed scene; partial failure (1 offline target doesn't block remaining steps); point-in-time schedule firing in IANA TZ; skipping missed runs after simulated downtime; edge-triggered event rules (no repeat while steady); `forDuration` hold + flap reset; `IF` time-of-day guards including midnight wrap (`22:00..06:00`); `cooldown` suppression.
- **`internal/api`:** Class B proxy strips spoofed actor headers and injects verified actor; `/api/events` sends initial `snapshot` then incremental deltas; static asset MIME types and security headers; `:80` redirects to `https://hub.mgt.home`.
