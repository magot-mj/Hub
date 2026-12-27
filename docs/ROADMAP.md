# Hub Control Room — Roadmap

## Phase 0: Host Network, DNS & Private PKI *(Scripts & Docs Ready — Awaiting User Activation)*
- [x] Create `/home/magot/projects/hub` repo layout (`network/`, `systemd/`, `server/`, `docs/`) + `/home/magot/projects/antigravity/hub` symlink
- [x] Document complete architecture, contracts & test plan in [DESIGN.md](DESIGN.md)
- [x] Author `network/` (`dns/mgt-home.conf`, `dns/hosts`, `pki.sh`, `apply.sh`, `check.sh`, `network/README.md`) and `systemd/hub.service` (`User=magot` + `AmbientCapabilities=CAP_NET_BIND_SERVICE`)
- [x] Verify script syntax, `dnsmasq --test`, and `/tmp` PKI `init`/`renew`/Name-Constraints self-test
- [ ] Run `./dev.sh pki init` interactively on `opti-7040f` (with your secret Root CA passphrase)
- [ ] Run `sudo ./network/apply.sh`
- [ ] Approve `192.168.0.0/25`, `192.168.0.128/25` routes and configure Split DNS `mgt.home` → `100.106.217.111` in Tailscale Admin Console
- [ ] Install `mgt-root-ca.crt` on client devices (Windows, Android, Firefox) and back up Root CA offline
- [ ] Run `./dev.sh net-check`

## Phase 1: Hub Core, CLI & Empty PWA Shell (`server/`)
- [ ] Write Go package interfaces & pre-implementation tests (`model`, `auth`, `store`, `registry`, `broker`, `api`, `web`, `cli`)
- [ ] Implement zero-dependency Go binary `~/.local/bin/hub`
- [ ] Verify Hub runs cleanly with **0 modules** and simulated mock Class A/B modules
- [ ] Install & enable `/etc/systemd/system/hub.service` (`User=magot`, `AmbientCapabilities=CAP_NET_BIND_SERVICE`)
- [ ] Integrate Podman `filebrowser` (`127.0.0.1:8080`) as a Class B `iframe` tab (`Files`) + optional `files.mgt.home` vhost

## Phase 2: First Real Class A Module — `trionesd` (HappyLighting / Triones BLE)
- [ ] Build standalone autonomous `trionesd` daemon + CLI (unbonded GATT, 30–50 ms pacing, status notifications, clock sync)
- [ ] Expose Class A `/manifest`, `/state`, `/command`, `/events`
- [ ] Plug into Hub via `hub ctl module add` (or UI "Probe & Add")
- [ ] Validate `prominence`, `visibleWhen`, color format, slider pacing, and live SSE updates

## Phase 3: Automation Engine & Automations UI
- [ ] Write deterministic clock tests & implement `server/internal/automation` (cancellable timed scenes, point-in-time schedules, `WHEN/FOR/IF/COOLDOWN` rules)
- [ ] Build calm dark Automations UI view
- [ ] Add room presence/light sensor module and wire evening transition scene

## Phase 4: Class B Integration — NetLock
- [ ] Finish NetLock `app.js` `mount`/`unmount`, `auth.go` `hub:` actor prefix check, and `--tailscale-device-only` flag (`web.go`, `api_test.go`, and `index.html` edits already done)
- [ ] Register NetLock in Hub `modules.d/netlock.json` with verified actor forwarding
- [ ] Optional: expose read-only summary + immediate tighten-only Class A facade (`/hub/*`) for Hub Overview & Scenes
