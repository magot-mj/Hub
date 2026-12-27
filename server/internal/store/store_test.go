package store

import (
	"hub/server/internal/model"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigAtomicAndPermissions(t *testing.T) {
	dir := t.TempDir()
	st, err := NewJSONStore(dir)
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}

	cfg, err := st.LoadConfig("America/Vancouver")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.AdminToken == "" || cfg.Timezone != "America/Vancouver" {
		t.Fatalf("unexpected default cfg: %+v", cfg)
	}
	info, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config.json perm = %o, want 0600", info.Mode().Perm())
	}
}

func TestModulesDFaultIsolation(t *testing.T) {
	dir := t.TempDir()
	st, err := NewJSONStore(dir)
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}

	if err := st.SaveModule(model.ModuleConfig{
		ID:       "desk-rgb",
		Class:    "device",
		Endpoint: "http://127.0.0.1:9101",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("SaveModule: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "modules.d", "broken.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write broken.json: %v", err)
	}

	mods, errs, err := st.LoadModules()
	if err != nil {
		t.Fatalf("LoadModules returned fatal err: %v", err)
	}
	if len(mods) != 1 || mods[0].ID != "desk-rgb" {
		t.Fatalf("mods = %+v, want [desk-rgb]", mods)
	}
	if len(errs) != 1 || errs[0].File != "broken.json" {
		t.Fatalf("errs = %+v, want [broken.json]", errs)
	}
}

func TestAuditAppendAndTail(t *testing.T) {
	st, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}

	if err := st.AppendAudit([]model.AuditEvent{
		{TimestampMs: 1, Actor: "hub:cli", ModuleID: "a", Action: "set", Outcome: "applied"},
		{TimestampMs: 2, Actor: "hub:cli", ModuleID: "b", Action: "set", Outcome: "offline"},
		{TimestampMs: 3, Actor: "hub:cli", ModuleID: "a", Action: "trigger", Outcome: "applied"},
	}); err != nil {
		t.Fatalf("AppendAudit: %v", err)
	}

	tail, err := st.ReadAuditTail("a", 1)
	if err != nil {
		t.Fatalf("ReadAuditTail: %v", err)
	}
	if len(tail) != 1 || tail[0].TimestampMs != 3 {
		t.Fatalf("tail = %+v, want timestamp 3", tail)
	}
}
