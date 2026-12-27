#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
NETWORK_DIR="$ROOT_DIR/network"
SERVER_DIR="$ROOT_DIR/server"
HUB_BIN="$HOME/.local/bin/hub"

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
}

cmd_build() {
    mkdir -p "$(dirname "$HUB_BIN")"
    (
        cd "$SERVER_DIR"
        go build -o "$HUB_BIN" ./cmd/hub
    )
    echo "Built $HUB_BIN ($("$HUB_BIN" version))"
}

cmd_deploy() {
    cmd_build
    sudo install -m 0755 "$HUB_BIN" /usr/local/bin/hub
    sudo systemctl restart hub.service
    sleep 1
    curl -fsS http://127.0.0.1:8760/health
    echo
}

cmd_status() {
    echo "Service: $(systemctl is-active hub.service || true)"
    "$HUB_BIN" ctl status
}

usage() {
    cat <<EOF
Usage: ./dev.sh <command>

Network & PKI Commands:
  pki [init|renew|status]  Manage private PKI in ~/.local/share/network/pki/
  net-check                Run non-destructive network, DNS, firewall & PKI checks
  net-status               Show PKI details and run network checks

Hub Commands:
  test                     Check gofmt, run go vet and race tests in server/
  build                    Build ~/.local/bin/hub from server/
  deploy                   Build ~/.local/bin/hub, restart hub.service, and check /health
  status                   Print hub.service status and hub ctl status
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
status) cmd_status ;;
-h | --help | help | "") usage ;;
*)
    usage >&2
    exit 1
    ;;
esac
