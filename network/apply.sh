#!/usr/bin/env bash
set -euo pipefail

# Idempotent host network setup for opti-7040f (Fedora).
# Run with: sudo ./network/apply.sh [--update-hosts] [--keep-tailscale-serve]

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UPDATE_HOSTS=0
KEEP_TS_SERVE=0
TAILSCALE_ROUTES="${TAILSCALE_ROUTES:-192.168.0.0/25,192.168.0.128/25}"

for arg in "$@"; do
    case "$arg" in
        --update-hosts) UPDATE_HOSTS=1 ;;
        --keep-tailscale-serve) KEEP_TS_SERVE=1 ;;
        -h|--help)
            cat <<EOF
Usage: sudo $(basename "$0") [--update-hosts] [--keep-tailscale-serve]

Flags:
  --update-hosts          Overwrite /etc/hosts.mgt.home with network/dns/hosts
  --keep-tailscale-serve  Skip 'tailscale serve reset' (leaves port 443 bound to tailscale serve)
EOF
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            exit 1
            ;;
    esac
done

if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    echo "ERROR: Run this script as root (e.g., sudo ./network/apply.sh)." >&2
    exit 1
fi

TARGET_USER="${SUDO_USER:-magot}"
TARGET_HOME="$(getent passwd "$TARGET_USER" | cut -d: -f6)"
if [[ -z "$TARGET_HOME" || ! -d "$TARGET_HOME" ]]; then
    echo "WARN: Could not resolve home directory for user '$TARGET_USER'; skipping user PKI import." >&2
    TARGET_HOME=""
fi

echo "==> [1/5] Installing dnsmasq config for mgt.home..."
install -d -m 0755 /etc/dnsmasq.d
install -m 0644 "$SCRIPT_DIR/dns/mgt-home.conf" /etc/dnsmasq.d/mgt-home.conf

if [[ ! -f /etc/hosts.mgt.home || "$UPDATE_HOSTS" -eq 1 ]]; then
    install -m 0644 "$SCRIPT_DIR/dns/hosts" /etc/hosts.mgt.home
    echo "    Installed /etc/hosts.mgt.home"
else
    echo "    Preserved existing /etc/hosts.mgt.home (pass --update-hosts to overwrite)"
fi

install -d -m 0755 /etc/systemd/system/dnsmasq.service.d
cat >/etc/systemd/system/dnsmasq.service.d/override.conf <<'EOF'
[Unit]
After=tailscaled.service network-online.target
Wants=tailscaled.service
EOF

dnsmasq --test
systemctl daemon-reload
systemctl enable dnsmasq.service
systemctl restart dnsmasq.service
echo "    dnsmasq.service is $(systemctl is-active dnsmasq.service)"

echo "==> [2/5] Configuring firewalld for tailscale0 (keeping enp0s31f6 locked in FedoraWorkstation)..."
if command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld; then
    firewall-cmd --permanent --zone=trusted --change-interface=tailscale0 >/dev/null

    if ! firewall-cmd --permanent --get-policies | tr ' ' '\n' | grep -qx 'tailscale-to-lan'; then
        firewall-cmd --permanent --new-policy=tailscale-to-lan >/dev/null
    fi
    firewall-cmd --permanent --policy=tailscale-to-lan --add-ingress-zone=trusted >/dev/null
    firewall-cmd --permanent --policy=tailscale-to-lan --add-egress-zone=FedoraWorkstation >/dev/null
    firewall-cmd --permanent --policy=tailscale-to-lan --set-target=ACCEPT >/dev/null
    firewall-cmd --reload >/dev/null
    echo "    tailscale0 -> trusted zone; policy tailscale-to-lan -> ACCEPT"
else
    echo "    WARN: firewalld is not active; skipped firewall rules." >&2
fi

echo "==> [3/5] Importing MGT Home Root CA into Fedora system trust (if generated)..."
ROOT_CA_SRC=""
if [[ -n "$TARGET_HOME" && -f "$TARGET_HOME/.local/share/network/pki/mgt-root-ca.crt" ]]; then
    ROOT_CA_SRC="$TARGET_HOME/.local/share/network/pki/mgt-root-ca.crt"
fi

if [[ -n "$ROOT_CA_SRC" ]]; then
    install -m 0644 "$ROOT_CA_SRC" /etc/pki/ca-trust/source/anchors/mgt-root-ca.crt
    update-ca-trust extract
    echo "    Trusted $ROOT_CA_SRC"
else
    echo "    SKIPPED: Root CA not found yet. Run './dev.sh pki init' as $TARGET_USER, then re-run this script."
fi

echo "==> [4/5] Advertising Tailscale /25+/25 LAN subnet routes (preserving exit node)..."
tailscale set --advertise-exit-node --advertise-routes="$TAILSCALE_ROUTES"
echo "    Advertised routes: $TAILSCALE_ROUTES (exit node preserved)"

echo "==> [5/5] Releasing port 443 from tailscale serve for hub..."
if [[ "$KEEP_TS_SERVE" -eq 1 ]]; then
    echo "    SKIPPED (--keep-tailscale-serve passed)."
else
    tailscale serve reset
    echo "    Cleared tailscale serve config so hub can bind 100.106.217.111:443."
    echo "    (Temporary rollback if needed before Phase 1: sudo tailscale serve --bg 8080)"
fi

echo
echo "Host network setup complete. Next steps:"
echo "  1. Tailscale Admin Console -> Machines -> opti-7040f -> Edit route settings -> approve 192.168.0.0/25 & 192.168.0.128/25"
echo "  2. Tailscale Admin Console -> DNS -> Nameservers -> Add custom -> 100.106.217.111 (Restrict to domain: mgt.home)"
echo "  3. Run: ./dev.sh net-check"
