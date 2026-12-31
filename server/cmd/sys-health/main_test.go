package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"hub/server/cmd/sys-health/collectors"
	"hub/server/internal/model"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTempLeafCert(t *testing.T, path string, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test.mgt.home"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
}

func TestSysHealthEndpoints(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	writeTempLeafCert(t, certPath, time.Now().Add(48*time.Hour))

	backupDir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "hub-2026-12-30.tar.gz"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write backup: %v", err)
	}

	probesDir := filepath.Join(dir, "probes.d")
	if err := os.MkdirAll(probesDir, 0o700); err != nil {
		t.Fatalf("mkdir probes: %v", err)
	}
	scriptPath := filepath.Join(dir, "custom-probe.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho '{\"probe.custom\": 42}'\n"), 0o755); err != nil {
		t.Fatalf("write probe script: %v", err)
	}
	probeJSON := `{"id":"custom","command":["` + scriptPath + `"],"entities":[{"id":"probe.custom","label":"Custom","type":"number","access":"ro","prominence":"secondary"}]}`
	if err := os.WriteFile(filepath.Join(probesDir, "custom.json"), []byte(probeJSON), 0o600); err != nil {
		t.Fatalf("write probe json: %v", err)
	}

	cfg := collectors.Config{
		Id:         "system",
		Name:       "System",
		Group:      "System",
		Mounts:     []collectors.MountSpec{{Id: "tmp", Label: "Temp", Path: dir, Primary: true}},
		Certs:      []collectors.CertSpec{{Id: "hub", Label: "TLS Cert", Path: certPath, Primary: true}},
		Backups:    []collectors.BackupSpec{{Id: "hub", Label: "Hub Backup", Path: backupDir}},
		EnableHost: true,
	}
	cfgPath := filepath.Join(dir, "config.json")
	rawCfg, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatalf("write cfg: %v", err)
	}

	srv, err := newServer(cfgPath, probesDir, dir)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	h := srv.handler()

	// Manifest
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, want 200", rec.Code)
	}
	var mf model.Manifest
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatalf("manifest json: %v", err)
	}
	if mf.Id != "system" || len(mf.Entities) < 7 {
		t.Fatalf("unexpected manifest: %+v", mf)
	}

	// State
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d, want 200", rec.Code)
	}
	var st model.State
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("state json: %v", err)
	}
	usedPct, ok := st.Values["storage.tmp.used_pct"].(float64)
	if !ok || usedPct < 0 || usedPct > 100 {
		t.Fatalf("storage.tmp.used_pct = %v, want 0..100", st.Values["storage.tmp.used_pct"])
	}
	certDays, ok := st.Values["cert.hub.days_left"].(float64)
	if !ok || certDays <= 0 || certDays > 3 {
		t.Fatalf("cert.hub.days_left = %v, want ~2", st.Values["cert.hub.days_left"])
	}
	if _, ok := st.Values["backup.hub.age_hours"].(float64); !ok {
		t.Fatalf("missing backup.hub.age_hours in %+v", st.Values)
	}
	if got, ok := st.Values["probe.custom"].(float64); !ok || got != 42 {
		t.Fatalf("probe.custom = %v, want 42", st.Values["probe.custom"])
	}

	// Events -> 404 (polling fallback)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("events status = %d, want 404", rec.Code)
	}
}
