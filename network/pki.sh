#!/usr/bin/env bash
set -euo pipefail
umask 077

# Private PKI manager for *.mgt.home (ECDSA P-256)
# - Offline Root CA (10 yr, AES-256 encrypted key; passphrase entered interactively)
# - Name-Constrained Intermediate CA (5 yr, critical permitted DNS:mgt.home + private/tailnet IPs)
# - Server Leaf (397 days, SANs for hub.mgt.home, *.mgt.home, 100.106.217.111, 127.0.0.1)

PKI_DIR="${PKI_DIR:-$HOME/.local/share/network/pki}"
ROOT_DIR="$PKI_DIR/root"
INTER_DIR="$PKI_DIR/intermediate"
TLS_DIR="$PKI_DIR/tls"

ROOT_KEY="$ROOT_DIR/mgt-root-ca.key"
ROOT_CRT="$ROOT_DIR/mgt-root-ca.crt"
ROOT_PUB_EXPORT="$PKI_DIR/mgt-root-ca.crt"
INTER_KEY="$INTER_DIR/mgt-intermediate-ca.key"
INTER_CRT="$INTER_DIR/mgt-intermediate-ca.crt"
LEAF_KEY="$TLS_DIR/privkey.pem"
LEAF_CRT="$TLS_DIR/cert.pem"
FULLCHAIN_CRT="$TLS_DIR/fullchain.pem"

ROOT_DAYS=3650
INTER_DAYS=1825
LEAF_DAYS=397

TAILSCALE_IP="${TAILSCALE_IP:-100.106.217.111}"
EXTRA_SANS="${EXTRA_SANS:-}"
TMPDIR_WORK=""

cleanup() {
    if [[ -n "$TMPDIR_WORK" && -d "$TMPDIR_WORK" ]]; then
        rm -rf "$TMPDIR_WORK"
    fi
}
trap cleanup EXIT

usage() {
    cat <<EOF
Usage: $(basename "$0") <command> [options]

Commands:
  init [--force]   Create Root CA (AES-256 encrypted), Name-Constrained Intermediate CA, and Server Leaf
  renew            Mint a fresh ${LEAF_DAYS}-day Server Leaf + fullchain using ONLY the Intermediate CA
  status           Inspect cert subjects, issuers, Name Constraints, SANs, expiry, and chain validity

Environment variables:
  PKI_DIR              Base PKI directory (default: \$HOME/.local/share/network/pki)
  TAILSCALE_IP         Tailscale IP included in leaf SAN (default: 100.106.217.111)
  EXTRA_SANS           Optional comma-separated extra SANs (e.g. "DNS:foo.mgt.home,IP:192.168.0.104")
  MGT_ROOT_CA_PASS_FD  Optional file descriptor supplying Root CA passphrase (for automated tests only)
EOF
}

write_openssl_cnf() {
    local cfg="$1"
    local san_line="DNS:hub.mgt.home, DNS:*.mgt.home, IP:${TAILSCALE_IP}, IP:127.0.0.1"
    if [[ -n "$EXTRA_SANS" ]]; then
        san_line="${san_line}, ${EXTRA_SANS}"
    fi
    cat >"$cfg" <<EOF
[req]
distinguished_name = dn
prompt = no

[dn]
CN = mgt.home

[v3_root]
basicConstraints = critical, CA:true, pathlen:1
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always

[v3_inter]
basicConstraints = critical, CA:true, pathlen:0
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always
nameConstraints = critical, permitted;DNS:mgt.home, permitted;IP:100.64.0.0/255.192.0.0, permitted;IP:192.168.0.0/255.255.255.0, permitted;IP:127.0.0.0/255.0.0.0

[v3_leaf]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = serverAuth
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always
subjectAltName = ${san_line}
EOF
}

mint_leaf() {
    local cfg="$1"
    local tmpdir="$2"

    if [[ ! -f "$INTER_KEY" || ! -f "$INTER_CRT" ]]; then
        echo "ERROR: Intermediate CA missing under $INTER_DIR (run 'init' first)." >&2
        exit 1
    fi

    mkdir -p "$TLS_DIR"
    chmod 700 "$TLS_DIR"

    local new_key="$tmpdir/privkey.pem"
    local csr="$tmpdir/leaf.csr"
    local new_crt="$tmpdir/cert.pem"

    openssl ecparam -name prime256v1 -genkey -noout -out "$new_key"
    openssl req -new -key "$new_key" \
        -subj "/O=MGT Home/CN=hub.mgt.home" \
        -config "$cfg" \
        -out "$csr"

    openssl x509 -req \
        -in "$csr" \
        -CA "$INTER_CRT" \
        -CAkey "$INTER_KEY" \
        -CAcreateserial \
        -CAserial "$INTER_DIR/mgt-intermediate-ca.srl" \
        -days "$LEAF_DAYS" \
        -sha256 \
        -extfile "$cfg" \
        -extensions v3_leaf \
        -out "$new_crt"

    chmod 600 "$new_key"
    chmod 644 "$new_crt"
    mv "$new_key" "$LEAF_KEY"
    mv "$new_crt" "$LEAF_CRT"
    cat "$LEAF_CRT" "$INTER_CRT" >"$FULLCHAIN_CRT"
    chmod 644 "$FULLCHAIN_CRT"

    echo "Minted server leaf (${LEAF_DAYS}d):"
    echo "  Key:       $LEAF_KEY"
    echo "  Cert:      $LEAF_CRT"
    echo "  Fullchain: $FULLCHAIN_CRT"
}

cmd_init() {
    local force=0
    if [[ "${1:-}" == "--force" ]]; then
        force=1
    elif [[ -n "${1:-}" ]]; then
        echo "Unknown option: $1" >&2
        usage >&2
        exit 1
    fi

    if [[ -e "$ROOT_KEY" || -e "$ROOT_CRT" ]] && [[ "$force" -ne 1 ]]; then
        echo "ERROR: Root CA already exists at $ROOT_DIR." >&2
        echo "Refusing to overwrite. Use 'renew' to rotate the server cert, or pass '--force' to wipe and recreate." >&2
        exit 1
    fi

    mkdir -p "$ROOT_DIR" "$INTER_DIR" "$TLS_DIR"
    chmod 700 "$PKI_DIR" "$ROOT_DIR" "$INTER_DIR" "$TLS_DIR"

    TMPDIR_WORK="$(mktemp -d)"
    local tmpdir="$TMPDIR_WORK"

    local cfg="$tmpdir/openssl.cnf"
    write_openssl_cnf "$cfg"

    local root_pass_file=""
    if [[ -n "${MGT_ROOT_CA_PASS_FD:-}" ]]; then
        root_pass_file="$tmpdir/root.pass"
        cat <&"${MGT_ROOT_CA_PASS_FD}" >"$root_pass_file"
        chmod 600 "$root_pass_file"
    fi

    local root_plain="$tmpdir/root-plain.key"
    echo "==> Generating ECDSA P-256 Root CA key (AES-256 encrypted)..."
    openssl ecparam -name prime256v1 -genkey -noout -out "$root_plain"

    if [[ -n "$root_pass_file" ]]; then
        openssl ec -in "$root_plain" -aes256 -passout "file:${root_pass_file}" -out "$ROOT_KEY" 2>/dev/null
    else
        echo "Enter a strong passphrase to encrypt your Offline Root CA private key:"
        openssl ec -in "$root_plain" -aes256 -out "$ROOT_KEY"
    fi
    rm -f "$root_plain"
    chmod 400 "$ROOT_KEY"

    echo "==> Signing Root CA certificate (${ROOT_DAYS}d)..."
    if [[ -n "$root_pass_file" ]]; then
        openssl req -new -x509 -key "$ROOT_KEY" -passin "file:${root_pass_file}" \
            -days "$ROOT_DAYS" -sha256 \
            -subj "/O=MGT Home/CN=MGT Home Root CA" \
            -config "$cfg" -extensions v3_root \
            -out "$ROOT_CRT"
    else
        echo "Re-enter Root CA passphrase to self-sign the Root CA certificate:"
        openssl req -new -x509 -key "$ROOT_KEY" \
            -days "$ROOT_DAYS" -sha256 \
            -subj "/O=MGT Home/CN=MGT Home Root CA" \
            -config "$cfg" -extensions v3_root \
            -out "$ROOT_CRT"
    fi
    chmod 644 "$ROOT_CRT"
    cp "$ROOT_CRT" "$ROOT_PUB_EXPORT"
    chmod 644 "$ROOT_PUB_EXPORT"

    echo "==> Generating Name-Constrained Intermediate CA (mgt.home + private/tailnet IPs, ${INTER_DAYS}d)..."
    openssl ecparam -name prime256v1 -genkey -noout -out "$INTER_KEY"
    chmod 600 "$INTER_KEY"

    local inter_csr="$tmpdir/inter.csr"
    openssl req -new -key "$INTER_KEY" \
        -subj "/O=MGT Home/CN=MGT Home Intermediate CA" \
        -config "$cfg" \
        -out "$inter_csr"

    if [[ -n "$root_pass_file" ]]; then
        openssl x509 -req \
            -in "$inter_csr" \
            -CA "$ROOT_CRT" -CAkey "$ROOT_KEY" -passin "file:${root_pass_file}" \
            -CAcreateserial -CAserial "$ROOT_DIR/mgt-root-ca.srl" \
            -days "$INTER_DAYS" -sha256 \
            -extfile "$cfg" -extensions v3_inter \
            -out "$INTER_CRT"
        rm -f "$root_pass_file"
    else
        echo "Re-enter Root CA passphrase to sign the Name-Constrained Intermediate CA:"
        openssl x509 -req \
            -in "$inter_csr" \
            -CA "$ROOT_CRT" -CAkey "$ROOT_KEY" \
            -CAcreateserial -CAserial "$ROOT_DIR/mgt-root-ca.srl" \
            -days "$INTER_DAYS" -sha256 \
            -extfile "$cfg" -extensions v3_inter \
            -out "$INTER_CRT"
    fi
    chmod 644 "$INTER_CRT"

    echo "==> Generating Server Leaf certificate..."
    mint_leaf "$cfg" "$tmpdir"

    echo "==> Verifying certificate chain..."
    openssl verify -CAfile "$ROOT_CRT" -untrusted "$INTER_CRT" "$LEAF_CRT"

    echo
    echo "PKI initialized under: $PKI_DIR"
    echo "Public Root CA to install on devices: $ROOT_PUB_EXPORT"
    echo "IMPORTANT: Back up $ROOT_KEY (and $ROOT_DIR/mgt-root-ca.crt) offline,"
    echo "then move $ROOT_KEY off this host so only the Name-Constrained Intermediate CA stays online."
}

cmd_renew() {
    TMPDIR_WORK="$(mktemp -d)"
    local tmpdir="$TMPDIR_WORK"

    local cfg="$tmpdir/openssl.cnf"
    write_openssl_cnf "$cfg"
    mint_leaf "$cfg" "$tmpdir"

    if [[ -f "$ROOT_PUB_EXPORT" ]]; then
        openssl verify -CAfile "$ROOT_PUB_EXPORT" -untrusted "$INTER_CRT" "$LEAF_CRT"
    elif [[ -f "$ROOT_CRT" ]]; then
        openssl verify -CAfile "$ROOT_CRT" -untrusted "$INTER_CRT" "$LEAF_CRT"
    else
        echo "WARN: Root CA cert not found locally; skipped full chain verify." >&2
    fi
}

cmd_status() {
    echo "PKI_DIR: $PKI_DIR"
    if [[ ! -d "$PKI_DIR" ]]; then
        echo "Not initialized yet." >&2
        exit 1
    fi

    local root_ref="$ROOT_PUB_EXPORT"
    if [[ ! -f "$root_ref" && -f "$ROOT_CRT" ]]; then
        root_ref="$ROOT_CRT"
    fi

    for label_path in "Root CA:$root_ref" "Intermediate CA:$INTER_CRT" "Server Leaf:$LEAF_CRT"; do
        local label="${label_path%%:*}"
        local path="${label_path#*:}"
        echo
        echo "--- $label ($path) ---"
        if [[ ! -f "$path" ]]; then
            echo "  MISSING"
            continue
        fi
        openssl x509 -in "$path" -noout -subject -issuer -dates -ext subjectAltName,nameConstraints,basicConstraints
    done

    echo
    echo "--- Chain Verification ---"
    if [[ -f "$root_ref" && -f "$INTER_CRT" && -f "$LEAF_CRT" ]]; then
        openssl verify -CAfile "$root_ref" -untrusted "$INTER_CRT" "$LEAF_CRT"
    else
        echo "  Incomplete PKI files." >&2
        exit 1
    fi
}

case "${1:-}" in
    init) shift; cmd_init "$@" ;;
    renew) cmd_renew ;;
    status) cmd_status ;;
    -h|--help|help|"") usage ;;
    *)
        echo "Unknown command: $1" >&2
        usage >&2
        exit 1
        ;;
esac
