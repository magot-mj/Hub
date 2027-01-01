# Hub Control Room — Roadmap

**Current Finalized Version:** `v0.2.0` *(Closed 2026-12-31 — commit `b10061b`, Phases 0–4 shipped)*

---

## Shipped & Closed (`v0.1.0` – `v0.2.0`)

### Phase 0: Host Network, DNS & Private PKI *(Shipped)*
- [x] Create `/home/magot/projects/hub` repo layout (`network/`, `systemd/`, `server/`, `docs/`)
- [x] Document complete architecture, contracts & test plan in [DESIGN.md](DESIGN.md)
- [x] Author `network/` (`dns/mgt-home.conf`, `dns/hosts`, `pki.sh`, `apply.sh`, `check.sh`, `network/README.md`) and `systemd/hub.service` (`User=magot` + `AmbientCapabilities=CAP_NET_BIND_SERVICE`)
- [x] Initialize PKI (`~/.local/share/network/pki/`), apply `dnsmasq` / `firewalld` / Tailscale `/25` routes + Split DNS `mgt.home` → `100.106.217.111`
- [x] Add DNS entries for `hub.mgt.home`, `opti.mgt.home`, `files.mgt.home`, `netlock.mgt.home`, `esp-wol.mgt.home`, and `rgb.mgt.home`

### Phase 1: Hub Core, CLI & PWA Shell (`v0.1.0` — Shipped)
- [x] Implement zero-dependency Go packages (`model`, `auth`, `store`, `registry`, `broker`, `api`, `web`, `cli`) with `-race` test suites
- [x] Install & enable `/etc/systemd/system/hub.service` (`User=magot`, `AmbientCapabilities=CAP_NET_BIND_SERVICE`, binary at `/usr/local/bin/hub`)
- [x] Integrate Podman FileBrowser Quantum (`127.0.0.1:8080`) as a Class B `iframe` tab (`files`) + `files.mgt.home` vhost
- [x] Add `vitals` Class A passive telemetry sidecar (`server/cmd/vitals`, `systemd/vitals.service`) with `collectors/` (`storage`, `cert`, `backup`, `host`) and zero-code-change `probes.d/*.json` drop-ins
- [x] Harden `systemd/hub.service`, stage binaries in `hub/bin/` (single `/usr/local/bin/hub` on `$PATH`), add `.bak` recovery + `5 MB` `audit.jsonl` gzip archiving, `./dev.sh backup`, and `scripts/pre-push` hook
- [x] Split `internal/api/server.go` into 4 files and `internal/web/static/app.js` into 7 flat ES modules
- [x] Add PWA icons (`hub-icon.svg`, `hub-192.png`, `hub-512.png`, `favicon.ico`) and calm dark slate UI shell

### Phase 2: First Real Class A Module — ESP32-S3 Room Lights (`rgb-wol` — Shipped)
- [x] Built standalone pure-C ESP-IDF v6.1 firmware (`/home/magot/projects/rgb-wol`) instead of host-side `trionesd` (`opti-7040f` has no Bluetooth adapter)
- [x] Persistent NimBLE GATT client, perceptual gamma 2.2 LUT, MicroLink Tailscale (`rgb.mgt.home`), `/hub/{manifest,state,command}`, and `/wol`
- [x] Grouped expanding mode pills (`Static | Fade | Pulse | Strobe | Jump`), inline static color editor, smooth slider pacing, and `release_ble` / `wake_opti` triggers

### Phase 3: Automation Engine & Automations UI (`v0.2.0` — Shipped)
- [x] Deterministic clock-injected `server/internal/automation` (relative-delay cancellable scenes, nested `sceneId` steps with cycle/depth validation, `template: true` reusable scenes, IANA schedules with skip-missed-runs, `WHEN/FOR/IF/COOLDOWN` edge-triggered rules)
- [x] CLI controls (`hub ctl scene list|run|cancel|cancel-all`) and live SSE progress events
- [x] Automations UI with blank defaults, non-distracting error toasts, Overview scene pills, and 1-box progressive drill-down picker (`buildDrilldownBox`) + `allowCustom` string autocomplete
- [x] Dotted `entityId`s (1–5 segments, ≤128 chars), `pathLabels`, `prominence: "hidden"`, 60s periodic manifest refresh, and no-echo `hub password set`
- [x] Standardized `Id` casing across Hub, NetLock, and `rgb-wol`; removed legacy host-only `hub_session` cookie cleanup

### Phase 4: Class B & Tighten-Only Class A Integration — NetLock (`v2.2.0` — Shipped)
- [x] Native `esmodule` mount (`mount`/`unmount`), fluid adaptive layout, `X-NetLock-Actor` prefix fix, and `--tailscale-device-only` listener support
- [x] Registered NetLock in Hub with read-only Overview metrics (`active_schedules`, `devices_total`, `pending_total`, `internet_blocked`, `suspend_active`, `kill_switch_min_left`, `groups_total`) and `hidden` tighten-only Class A facade (`/hub/{manifest,state,command,events}` SSE)
- [x] Group-scoped `all.*` and `<groupId>.*` actions (`lock`, `{focus,blackout,freeze}.{custom,non_essential,all}`, `suspend`, `restrict`) with Option 1B lock-time semantics and installed-app autocomplete (with global fallback for empty groups)
- [x] Finalized active module IDs: `files`, `netlock`, `rgb-wol`, `vitals`

---

## Ongoing Hygiene
- [ ] Back up Root CA key offline and install `mgt-root-ca.crt` on any new client device

---

## Next Version Plan (`v0.3.0` — Planning)

*Suggestions and ideas discussed after closing `v0.2.0` will be tracked here before implementation.*

- [ ] Room presence/ambient-light sensor module wired to evening transition scene
- [ ] Additional autonomous room hardware modules (audio / speaker presets, sensors)
- [ ] Optional speaker/audio profile integration inside scenes
- [ ] FileBrowser overview manifest polish (additional metrics if desired)
- [ ] Live Record scene builder (capture Class A commands performed live on Overview into a scene draft)
