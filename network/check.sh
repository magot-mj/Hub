#!/usr/bin/env bash
set -euo pipefail

# Non-destructive verification suite for opti-7040f host networking & PKI.

PKI_DIR="${PKI_DIR:-$HOME/.local/share/network/pki}"
TAILSCALE_IP="${TAILSCALE_IP:-100.106.217.111}"

PASS=0
WARN=0
FAIL=0

ok()   { printf '  [PASS] %s\n' "$1"; PASS=$((PASS + 1)); }
warn() { printf '  [WARN] %s\n' "$1"; WARN=$((WARN + 1)); }
fail() { printf '  [FAIL] %s\n' "$1"; FAIL=$((FAIL + 1)); }

dns_query() {
    local server="$1" name="$2" qtype="$3"
    python3 - "$server" "$name" "$qtype" <<'PY'
import random, socket, struct, sys

server, name, qtype_str = sys.argv[1], sys.argv[2], sys.argv[3]
qtype = {"A": 1, "AAAA": 28}[qtype_str]
txid = random.randint(0, 65535)
header = struct.pack("!HHHHHH", txid, 0x0100, 1, 0, 0, 0)
qname = b"".join(bytes([len(p)]) + p.encode("ascii") for p in name.strip(".").split(".")) + b"\x00"
pkt = header + qname + struct.pack("!HH", qtype, 1)

sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
sock.settimeout(2.0)
try:
    sock.sendto(pkt, (server, 53))
    resp, _ = sock.recvfrom(4096)
finally:
    sock.close()

_, flags, qdcount, ancount, _, _ = struct.unpack("!HHHHHH", resp[:12])
rcode = flags & 0x0F

def skip_name(buf, off):
    while True:
        ln = buf[off]
        if ln == 0:
            return off + 1
        if (ln & 0xC0) == 0xC0:
            return off + 2
        off += 1 + ln

off = 12
for _ in range(qdcount):
    off = skip_name(resp, off) + 4

answers = []
for _ in range(ancount):
    off = skip_name(resp, off)
    rtype, _, _, rdlen = struct.unpack("!HHIH", resp[off:off + 10])
    off += 10
    rdata = resp[off:off + rdlen]
    off += rdlen
    if rtype == 1 and rdlen == 4:
        answers.append(socket.inet_ntop(socket.AF_INET, rdata))
    elif rtype == 28 and rdlen == 16:
        answers.append(socket.inet_ntop(socket.AF_INET6, rdata))

print(f"rcode={rcode} answers={','.join(answers)}")
PY
}

echo "=== 1. Private PKI ($PKI_DIR) ==="
ROOT_REF="$PKI_DIR/mgt-root-ca.crt"
[[ ! -f "$ROOT_REF" && -f "$PKI_DIR/root/mgt-root-ca.crt" ]] && ROOT_REF="$PKI_DIR/root/mgt-root-ca.crt"
INTER_CRT="$PKI_DIR/intermediate/mgt-intermediate-ca.crt"
INTER_KEY="$PKI_DIR/intermediate/mgt-intermediate-ca.key"
LEAF_CRT="$PKI_DIR/tls/cert.pem"
LEAF_KEY="$PKI_DIR/tls/privkey.pem"
FULLCHAIN_CRT="$PKI_DIR/tls/fullchain.pem"

if [[ -f "$ROOT_REF" && -f "$INTER_CRT" && -f "$LEAF_CRT" && -f "$LEAF_KEY" && -f "$FULLCHAIN_CRT" ]]; then
    ok "PKI files present"

    dir_mode="$(stat -c '%a' "$PKI_DIR")"
    [[ "$dir_mode" == "700" ]] && ok "PKI dir mode is 0700" || warn "PKI dir mode is $dir_mode (want 700)"

    leaf_key_mode="$(stat -c '%a' "$LEAF_KEY")"
    [[ "$leaf_key_mode" == "600" || "$leaf_key_mode" == "400" ]] && ok "Leaf key mode is $leaf_key_mode" || fail "Leaf key mode is $leaf_key_mode (want 600 or 400)"

    if [[ -f "$INTER_KEY" ]]; then
        inter_key_mode="$(stat -c '%a' "$INTER_KEY")"
        [[ "$inter_key_mode" == "600" || "$inter_key_mode" == "400" ]] && ok "Intermediate key mode is $inter_key_mode" || fail "Intermediate key mode is $inter_key_mode (want 600 or 400)"
    fi

    if [[ -f "$PKI_DIR/root/mgt-root-ca.key" ]]; then
        warn "Root CA private key still on host (move offline after backup)"
    else
        ok "Root CA private key is offline (not present on host)"
    fi

    if openssl verify -CAfile "$ROOT_REF" -untrusted "$INTER_CRT" "$LEAF_CRT" >/dev/null 2>&1; then
        ok "OpenSSL chain verification passed"
    else
        fail "OpenSSL chain verification failed"
    fi

    inter_text="$(openssl x509 -in "$INTER_CRT" -noout -text)"
    if grep -q "Name Constraints" <<<"$inter_text" && grep -q "DNS:mgt.home" <<<"$inter_text"; then
        ok "Intermediate CA has Name Constraints including DNS:mgt.home"
    else
        fail "Intermediate CA missing Name Constraints for DNS:mgt.home"
    fi

    leaf_text="$(openssl x509 -in "$LEAF_CRT" -noout -text)"
    if grep -q "DNS:hub.mgt.home" <<<"$leaf_text" && grep -q "DNS:\*\.mgt\.home" <<<"$leaf_text" && grep -q "IP Address:${TAILSCALE_IP}" <<<"$leaf_text"; then
        ok "Leaf SANs cover hub.mgt.home, *.mgt.home, and ${TAILSCALE_IP}"
    else
        fail "Leaf SANs missing expected DNS/IP entries"
    fi

    if openssl x509 -in "$LEAF_CRT" -noout -checkend $((30 * 86400)) >/dev/null 2>&1; then
        ok "Leaf cert valid for at least 30 days"
    else
        warn "Leaf cert expires within 30 days (run './dev.sh pki renew')"
    fi
else
    fail "PKI not initialized yet (run './dev.sh pki init')"
fi

echo
echo "=== 2. Fedora System Trust ==="
if command -v trust >/dev/null 2>&1 && trust list 2>/dev/null | grep -qi "MGT Home Root CA"; then
    ok "MGT Home Root CA trusted by Fedora system store"
else
    warn "MGT Home Root CA not in Fedora system trust (re-run 'sudo ./network/apply.sh')"
fi

echo
echo "=== 3. dnsmasq (mgt.home) ==="
if systemctl is-active --quiet dnsmasq.service; then
    ok "dnsmasq.service is active"
else
    fail "dnsmasq.service is not active"
fi

if ss -uln 2>/dev/null | grep -q "${TAILSCALE_IP}:53"; then
    ok "dnsmasq listening on ${TAILSCALE_IP}:53 (UDP)"
else
    fail "Nothing listening on ${TAILSCALE_IP}:53 (UDP)"
fi

if ss -uln 2>/dev/null | grep -q "127.0.0.53"; then
    ok "systemd-resolved still intact on 127.0.0.53"
else
    warn "systemd-resolved listener on 127.0.0.53 not seen"
fi

if res="$(dns_query "$TAILSCALE_IP" "hub.mgt.home" "A" 2>/dev/null)"; then
    if [[ "$res" == "rcode=0 answers=${TAILSCALE_IP}" ]]; then
        ok "A hub.mgt.home -> ${TAILSCALE_IP}"
    else
        fail "A hub.mgt.home unexpected reply: $res"
    fi
else
    fail "Failed DNS A query for hub.mgt.home @${TAILSCALE_IP}"
fi

if res="$(dns_query "$TAILSCALE_IP" "opti.mgt.home" "A" 2>/dev/null)"; then
    if [[ "$res" == "rcode=0 answers=${TAILSCALE_IP}" ]]; then
        ok "A opti.mgt.home -> ${TAILSCALE_IP}"
    else
        fail "A opti.mgt.home unexpected reply: $res"
    fi
else
    fail "Failed DNS A query for opti.mgt.home @${TAILSCALE_IP}"
fi

if res="$(dns_query "$TAILSCALE_IP" "hub.mgt.home" "AAAA" 2>/dev/null)"; then
    if [[ "$res" == "rcode=0 answers=" ]]; then
        ok "AAAA hub.mgt.home -> NOERROR (empty, dual-stack safe)"
    else
        fail "AAAA hub.mgt.home unexpected reply: $res"
    fi
else
    fail "Failed DNS AAAA query for hub.mgt.home @${TAILSCALE_IP}"
fi

if res="$(dns_query "$TAILSCALE_IP" "nonexistent.mgt.home" "A" 2>/dev/null)"; then
    if [[ "$res" == "rcode=3 answers=" ]]; then
        ok "A nonexistent.mgt.home -> NXDOMAIN"
    else
        fail "A nonexistent.mgt.home unexpected reply: $res"
    fi
else
    fail "Failed DNS A query for nonexistent.mgt.home @${TAILSCALE_IP}"
fi

echo
echo "=== 4. Firewalld ==="
if command -v firewall-cmd >/dev/null 2>&1; then
    zones="$(firewall-cmd --get-active-zones 2>/dev/null || true)"
    if awk '/^trusted$/{f=1;next} /^[^ ]/{f=0} f && /tailscale0/{found=1} END{exit !found}' <<<"$zones"; then
        ok "firewalld: tailscale0 assigned to trusted zone"
    else
        fail "firewalld: tailscale0 not in trusted zone (may need sudo or apply.sh)"
    fi
    if awk '/^FedoraWorkstation$/{f=1;next} /^[^ ]/{f=0} f && /enp0s31f6/{found=1} END{exit !found}' <<<"$zones"; then
        ok "firewalld: enp0s31f6 remains in FedoraWorkstation zone"
    else
        warn "firewalld: could not confirm enp0s31f6 in FedoraWorkstation"
    fi
    policies="$(firewall-cmd --get-active-policies 2>/dev/null || true)"
    if grep -q "tailscale-to-lan" <<<"$policies"; then
        ok "firewalld: tailscale-to-lan policy active"
    else
        warn "firewalld: tailscale-to-lan policy not confirmed active (check with sudo firewall-cmd --get-active-policies)"
    fi
fi

echo
echo "=== 5. Tailscale Routes & Port 443 ==="
ts_json="$(tailscale status --json 2>/dev/null || true)"
if [[ -n "$ts_json" ]]; then
    if python3 - "$ts_json" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
self_info = d.get("Self", {})
allowed = set(self_info.get("AllowedIPs") or [])
primary = set(self_info.get("PrimaryRoutes") or [])
ok_adv = {"192.168.0.0/25", "192.168.0.128/25"}.issubset(allowed)
print(f"allowed={sorted(allowed)} primary={sorted(primary)}")
sys.exit(0 if ok_adv else 2)
PY
    then
        ok "Tailscale node reflects /25+/25 routes (check Admin Console if PrimaryRoutes is still empty)"
    else
        warn "Tailscale /25+/25 routes not yet approved/active (approve in Admin Console after apply.sh)"
    fi
else
    warn "Could not read tailscale status --json"
fi

if ss -tlnp 2>/dev/null | grep -q "${TAILSCALE_IP}.*:443"; then
    warn "Port ${TAILSCALE_IP}:443 is currently in use (expected before Phase 1 only if tailscale serve was kept, or after Phase 1 by hub)"
else
    ok "Port ${TAILSCALE_IP}:443 is free and ready for hub"
fi

echo
echo "Summary: ${PASS} passed, ${WARN} warnings, ${FAIL} failed"
[[ "$FAIL" -eq 0 ]]
