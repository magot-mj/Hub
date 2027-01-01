#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
NETWORK_DIR="$ROOT_DIR/network"
SERVER_DIR="$ROOT_DIR/server"
BIN_DIR="$ROOT_DIR/bin"
HUB_BIN="$BIN_DIR/hub"
VITALS_BIN="$BIN_DIR/vitals"
INSTALLED_HUB_BIN="/usr/local/bin/hub"
INSTALLED_VITALS_BIN="$HOME/.local/bin/vitals"
DATA_DIR="$HOME/.local/share/hub"
BACKUP_DIR="/mnt/data/backup/hub"
ARCHIVE_DIR="/mnt/data/archive/hub/backups"
BACKUP_KEEP="${BACKUP_KEEP:-14}"

cmd_pki() { "$NETWORK_DIR/pki.sh" "$@"; }
cmd_net_check() { "$NETWORK_DIR/check.sh" "$@"; }
cmd_net_status() {
    "$NETWORK_DIR/pki.sh" status || true
    echo
    "$NETWORK_DIR/check.sh" || true
}

cmd_test() {
    (
        cd "$SERVER_DIR"
        local unformatted
        unformatted="$(gofmt -l .)"
        if [[ -n "$unformatted" ]]; then
            echo "gofmt needed for:" >&2
            echo "$unformatted" >&2
            exit 1
        fi
        CCACHE_DISABLE=1 go vet ./...
        CCACHE_DISABLE=1 go test -count=1 -race ./...
    )
    if command -v node >/dev/null 2>&1; then
        for f in "$SERVER_DIR"/internal/web/static/*.js; do
            node --input-type=module --check < "$f"
        done
    fi
}

cmd_build() {
    mkdir -p "$BIN_DIR"
    (
        cd "$SERVER_DIR"
        go build -o "$HUB_BIN" ./cmd/hub
        go build -o "$VITALS_BIN" ./cmd/vitals
    )
    echo "Built $HUB_BIN ($("$HUB_BIN" version))"
    echo "Built $VITALS_BIN ($("$VITALS_BIN" --version))"
}

cmd_deploy_vitals() {
    if [[ ! -x "$VITALS_BIN" ]]; then
        mkdir -p "$BIN_DIR"
        (
            cd "$SERVER_DIR"
            go build -o "$VITALS_BIN" ./cmd/vitals
        )
    fi
    mkdir -p "$(dirname "$INSTALLED_VITALS_BIN")" "$HOME/.config/systemd/user"
    install -m 0755 "$VITALS_BIN" "$INSTALLED_VITALS_BIN"
    install -m 0644 "$ROOT_DIR/systemd/vitals.service" "$HOME/.config/systemd/user/vitals.service"
    systemctl --user daemon-reload
    systemctl --user enable --now vitals.service
    systemctl --user restart vitals.service
    sleep 1
    curl -fsS http://127.0.0.1:8766/manifest >/dev/null && echo "vitals: healthy on 127.0.0.1:8766"
}

cmd_deploy() {
    cmd_build
    rm -f "$HOME/.local/bin/hub"
    sudo install -m 0755 "$HUB_BIN" "$INSTALLED_HUB_BIN"
    sudo install -m 0644 "$ROOT_DIR/systemd/hub.service" /etc/systemd/system/hub.service
    sudo systemctl daemon-reload
    sudo systemctl restart hub.service
    sleep 1
    curl -fsS http://127.0.0.1:8760/health
    echo
    cmd_deploy_vitals
}

cmd_status() {
    echo "hub.service:    $(systemctl is-active hub.service || true)"
    echo "vitals.service: $(systemctl --user is-active vitals.service || true)"
    if [[ -x "$HUB_BIN" && -x "$INSTALLED_HUB_BIN" ]]; then
        local local_sha inst_sha
        local_sha="$(sha256sum "$HUB_BIN" | awk '{print $1}')"
        inst_sha="$(sha256sum "$INSTALLED_HUB_BIN" | awk '{print $1}')"
        if [[ "$local_sha" != "$inst_sha" ]]; then
            echo "WARNING: $HUB_BIN differs from $INSTALLED_HUB_BIN (run ./dev.sh deploy)" >&2
        fi
    fi
    if [[ -x "$INSTALLED_HUB_BIN" ]]; then
        "$INSTALLED_HUB_BIN" ctl status
    elif [[ -x "$HUB_BIN" ]]; then
        "$HUB_BIN" ctl status
    else
        echo "No hub binary found" >&2
        exit 1
    fi
}

cmd_backup() {
    if [[ ! -d "$DATA_DIR" ]]; then
        echo "Data dir not found: $DATA_DIR" >&2
        exit 1
    fi
    mkdir -p "$BACKUP_DIR"
    local ts archive
    ts="$(date -u +%Y-%m-%d_%H%M%S)"
    archive="$BACKUP_DIR/hub-$ts.tar.gz"
    tar -C "$DATA_DIR" --exclude='*.tmp' --exclude='*.lck' -czf "$archive" .
    chmod 0600 "$archive"
    echo "Created $archive"

    local old_list
    old_list="$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'hub-*.tar.gz' -printf '%T@ %p\n' | sort -nr | tail -n +"$((BACKUP_KEEP + 1))" | awk '{print $2}')"
    if [[ -n "$old_list" ]]; then
        if mkdir -p "$ARCHIVE_DIR" 2>/dev/null; then
            while IFS= read -r f; do
                mv "$f" "$ARCHIVE_DIR/"
                echo "Archived $f -> $ARCHIVE_DIR/"
            done <<< "$old_list"
        else
            echo "WARNING: archive dir $ARCHIVE_DIR unavailable; keeping older backups in $BACKUP_DIR" >&2
        fi
    fi
}

cmd_install_hooks() {
    ln -snf ../../scripts/pre-push "$ROOT_DIR/.git/hooks/pre-push"
    chmod +x "$ROOT_DIR/scripts/pre-push"
    echo "Installed .git/hooks/pre-push -> ../../scripts/pre-push"
}

usage() {
    cat <<EOF
Usage: ./dev.sh <command>

Network & PKI Commands:
  pki [init|renew|status]  Manage private PKI in ~/.local/share/network/pki/
  net-check                Run non-destructive network, DNS, firewall & PKI checks
  net-status               Show PKI details and run network checks

Hub Commands:
  test                     Check gofmt, run go vet/race tests, and check JS modules
  build                    Build bin/hub and bin/vitals
  deploy                   Build & install /usr/local/bin/hub, harden hub.service, deploy vitals
  deploy-vitals            Install and restart vitals.service
  status                   Print service states, binary drift warning, and hub ctl status
  backup                   Archive ~/.local/share/hub to /mnt/data/backup/hub/ (older -> /mnt/data/archive)
  install-hooks            Symlink .git/hooks/pre-push -> scripts/pre-push
EOF
}

case "${1:-}" in
pki)
    shift
    cmd_pki "$@"
    ;;
net-check)
    shift
    cmd_net_check "$@"
    ;;
net-status) cmd_net_status ;;
test) cmd_test ;;
build) cmd_build ;;
deploy) cmd_deploy ;;
deploy-vitals) cmd_deploy_vitals ;;
status) cmd_status ;;
backup) cmd_backup ;;
install-hooks) cmd_install_hooks ;;
-h | --help | help | "") usage ;;
*)
    usage >&2
    exit 1
    ;;
esac
