package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hub/server/internal/model"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var validModuleIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func IsValidModuleID(id string) bool {
	return validModuleIDRe.MatchString(id)
}

type JSONStore struct {
	mu         sync.RWMutex
	dir        string
	modulesDir string
	configPath string
	autoPath   string
	uiPath     string
	auditPath  string
}

func NewJSONStore(dir string) (*JSONStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("data directory cannot be empty")
	}
	modulesDir := filepath.Join(dir, "modules.d")
	if err := os.MkdirAll(modulesDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dirs: %w", err)
	}
	return &JSONStore{
		dir:        dir,
		modulesDir: modulesDir,
		configPath: filepath.Join(dir, "config.json"),
		autoPath:   filepath.Join(dir, "automations.json"),
		uiPath:     filepath.Join(dir, "ui.json"),
		auditPath:  filepath.Join(dir, "audit.jsonl"),
	}, nil
}

func (s *JSONStore) LoadConfig(defaultTZ string) (*model.ServerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if data, err := os.ReadFile(s.configPath); err == nil {
		var cfg model.ServerConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("parse config.json: %w", err)
		}
		if cfg.Timezone == "" {
			cfg.Timezone = defaultTZ
		}
		return &cfg, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	home, _ := os.UserHomeDir()
	pkiTLS := filepath.Join(home, ".local", "share", "network", "pki", "tls")
	tok, err := randomTokenHex(32)
	if err != nil {
		return nil, err
	}
	cfg := &model.ServerConfig{
		ListenHTTPS:       "100.106.217.111:443",
		ListenHTTP:        "100.106.217.111:80",
		ListenLocal:       "127.0.0.1:8760",
		PublicURL:         "https://hub.mgt.home",
		TLSCertPath:       filepath.Join(pkiTLS, "fullchain.pem"),
		TLSKeyPath:        filepath.Join(pkiTLS, "privkey.pem"),
		AdminToken:        tok,
		TrustedAdminNodes: []string{},
		Timezone:          defaultTZ,
	}
	if err := writeJSONAtomic(s.configPath, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (s *JSONStore) SaveConfig(cfg *model.ServerConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSONAtomic(s.configPath, cfg)
}

func (s *JSONStore) LoadModules() ([]model.ModuleConfig, []model.ModuleLoadError, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.modulesDir)
	if err != nil {
		return nil, nil, fmt.Errorf("read modules.d: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var mods []model.ModuleConfig
	var errs []model.ModuleLoadError
	seen := map[string]bool{}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.modulesDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, model.ModuleLoadError{File: e.Name(), Error: err.Error()})
			continue
		}
		var m model.ModuleConfig
		if err := json.Unmarshal(data, &m); err != nil {
			errs = append(errs, model.ModuleLoadError{File: e.Name(), Error: "invalid JSON: " + err.Error()})
			continue
		}
		if err := validateModuleConfig(&m); err != nil {
			errs = append(errs, model.ModuleLoadError{File: e.Name(), ID: m.ID, Error: err.Error()})
			continue
		}
		if seen[m.ID] {
			errs = append(errs, model.ModuleLoadError{File: e.Name(), ID: m.ID, Error: "duplicate module id"})
			continue
		}
		seen[m.ID] = true
		mods = append(mods, m)
	}
	return mods, errs, nil
}

func (s *JSONStore) SaveModule(mod model.ModuleConfig) error {
	if err := validateModuleConfig(&mod); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSONAtomic(filepath.Join(s.modulesDir, mod.ID+".json"), mod)
}

func (s *JSONStore) DeleteModule(id string) error {
	if !IsValidModuleID(id) {
		return errors.New("invalid module id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.modulesDir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *JSONStore) LoadAutomations() (*model.Automations, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.autoPath)
	if errors.Is(err, os.ErrNotExist) {
		return &model.Automations{
			Scenes:    []model.Scene{},
			Schedules: []model.Schedule{},
			Rules:     []model.Rule{},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	var auto model.Automations
	if err := json.Unmarshal(data, &auto); err != nil {
		return nil, fmt.Errorf("parse automations.json: %w", err)
	}
	if auto.Scenes == nil {
		auto.Scenes = []model.Scene{}
	}
	if auto.Schedules == nil {
		auto.Schedules = []model.Schedule{}
	}
	if auto.Rules == nil {
		auto.Rules = []model.Rule{}
	}
	return &auto, nil
}

func (s *JSONStore) SaveAutomations(auto *model.Automations) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSONAtomic(s.autoPath, auto)
}

func (s *JSONStore) LoadUI() (*model.UIConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.uiPath)
	if errors.Is(err, os.ErrNotExist) {
		return &model.UIConfig{Modules: map[string]model.UIModuleOverride{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var ui model.UIConfig
	if err := json.Unmarshal(data, &ui); err != nil {
		return nil, fmt.Errorf("parse ui.json: %w", err)
	}
	if ui.Modules == nil {
		ui.Modules = map[string]model.UIModuleOverride{}
	}
	return &ui, nil
}

func (s *JSONStore) SaveUI(ui *model.UIConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSONAtomic(s.uiPath, ui)
}

func (s *JSONStore) AppendAudit(events []model.AuditEvent) error {
	if len(events) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open audit.jsonl: %w", err)
	}
	defer f.Close()

	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return nil
}

func (s *JSONStore) ReadAuditTail(moduleID string, limit int) ([]model.AuditEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	f, err := os.Open(s.auditPath)
	if errors.Is(err, os.ErrNotExist) {
		return []model.AuditEvent{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make([]model.AuditEvent, 0, limit)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var ev model.AuditEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		if moduleID != "" && ev.ModuleID != moduleID {
			continue
		}
		out = append(out, ev)
		if len(out) > limit {
			out = out[1:]
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return out, nil
}

func validateModuleConfig(m *model.ModuleConfig) error {
	m.ID = strings.TrimSpace(m.ID)
	m.Class = strings.TrimSpace(m.Class)
	m.Endpoint = strings.TrimSpace(m.Endpoint)
	if !IsValidModuleID(m.ID) {
		return fmt.Errorf("invalid module id %q", m.ID)
	}
	if m.Class == "" {
		m.Class = "device"
	}
	if m.Class != "device" && m.Class != "app" {
		return fmt.Errorf("invalid module class %q (want device or app)", m.Class)
	}
	if !strings.HasPrefix(m.Endpoint, "http://") && !strings.HasPrefix(m.Endpoint, "https://") && !strings.HasPrefix(m.Endpoint, "unix://") {
		return fmt.Errorf("invalid endpoint %q (want http://, https://, or unix://)", m.Endpoint)
	}
	if m.Class == "app" && m.UIMode == "" {
		m.UIMode = "iframe"
	}
	if m.Class == "app" && m.UIMode != "esmodule" && m.UIMode != "iframe" {
		return fmt.Errorf("invalid uiMode %q (want esmodule or iframe)", m.UIMode)
	}
	if m.PollSec <= 0 {
		m.PollSec = 10
	}
	return nil
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func randomTokenHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
