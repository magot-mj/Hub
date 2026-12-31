package store

import (
	"bufio"
	"compress/gzip"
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
	"time"
)

const (
	DefaultMaxAuditBytes int64 = 5 * 1024 * 1024
	DefaultArchiveDir          = "/mnt/data/archive"
)

var validModuleIdRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func IsValidModuleId(id string) bool {
	return validModuleIdRe.MatchString(id)
}

type JSONStore struct {
	mu            sync.RWMutex
	dir           string
	modulesDir    string
	configPath    string
	autoPath      string
	uiPath        string
	auditPath     string
	maxAuditBytes int64
	archiveDir    string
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
		dir:           dir,
		modulesDir:    modulesDir,
		configPath:    filepath.Join(dir, "config.json"),
		autoPath:      filepath.Join(dir, "automations.json"),
		uiPath:        filepath.Join(dir, "ui.json"),
		auditPath:     filepath.Join(dir, "audit.jsonl"),
		maxAuditBytes: DefaultMaxAuditBytes,
		archiveDir:    filepath.Join(DefaultArchiveDir, "hub"),
	}, nil
}

func (s *JSONStore) SetArchiveDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.archiveDir = strings.TrimSpace(dir)
}

func (s *JSONStore) LoadConfig(defaultTZ string) (*model.ServerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if data, err := os.ReadFile(s.configPath); err == nil {
		var cfg model.ServerConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			if !recoverFromBak(s.configPath, &cfg) {
				return nil, fmt.Errorf("parse config.json: %w", err)
			}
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
			errs = append(errs, model.ModuleLoadError{File: e.Name(), Id: m.Id, Error: err.Error()})
			continue
		}
		if seen[m.Id] {
			errs = append(errs, model.ModuleLoadError{File: e.Name(), Id: m.Id, Error: "duplicate module id"})
			continue
		}
		seen[m.Id] = true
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
	return writeJSONAtomic(filepath.Join(s.modulesDir, mod.Id+".json"), mod)
}

func (s *JSONStore) DeleteModule(id string) error {
	if !IsValidModuleId(id) {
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
		if !recoverFromBak(s.autoPath, &auto) {
			return nil, fmt.Errorf("parse automations.json: %w", err)
		}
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
		if !recoverFromBak(s.uiPath, &ui) {
			return nil, fmt.Errorf("parse ui.json: %w", err)
		}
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

	s.rotateAuditIfNeededLocked()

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

func (s *JSONStore) ReadAuditTail(moduleId string, limit int) ([]model.AuditEvent, error) {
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
		if moduleId != "" && ev.ModuleId != moduleId {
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
	m.Id = strings.TrimSpace(m.Id)
	m.Class = strings.TrimSpace(m.Class)
	m.Endpoint = strings.TrimSpace(m.Endpoint)
	if !IsValidModuleId(m.Id) {
		return fmt.Errorf("invalid module id %q", m.Id)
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

func (s *JSONStore) rotateAuditIfNeededLocked() {
	if s.maxAuditBytes <= 0 {
		return
	}
	info, err := os.Stat(s.auditPath)
	if err != nil || info.Size() < s.maxAuditBytes {
		return
	}

	rot1 := s.auditPath + ".1"
	rot2 := s.auditPath + ".2"

	if _, err := os.Stat(rot2); err == nil {
		if err := s.archiveAuditFileLocked(rot2); err != nil {
			fmt.Fprintf(os.Stderr, "store: archive %s: %v\n", filepath.Base(rot2), err)
			return
		}
	}
	if _, err := os.Stat(rot1); err == nil {
		if err := os.Rename(rot1, rot2); err != nil {
			fmt.Fprintf(os.Stderr, "store: rotate .1 -> .2: %v\n", err)
			return
		}
	}
	if err := os.Rename(s.auditPath, rot1); err != nil {
		fmt.Fprintf(os.Stderr, "store: rotate audit.jsonl -> .1: %v\n", err)
	}
}

func (s *JSONStore) archiveAuditFileLocked(srcPath string) error {
	name := fmt.Sprintf("hub-audit-%s.jsonl.gz", time.Now().UTC().Format("2006-01-02_150405"))
	if s.archiveDir != "" {
		primary := filepath.Join(s.archiveDir, "audit")
		if err := os.MkdirAll(primary, 0o700); err == nil {
			if err := gzipFileAtomic(srcPath, filepath.Join(primary, name)); err == nil {
				return os.Remove(srcPath)
			} else {
				fmt.Fprintf(os.Stderr, "store: archive to %s failed (%v); falling back locally\n", primary, err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "store: archive dir %s unavailable (%v); falling back locally\n", primary, err)
		}
	}
	targetDir := filepath.Join(s.dir, "audit-archive")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	if err := gzipFileAtomic(srcPath, filepath.Join(targetDir, name)); err != nil {
		return err
	}
	return os.Remove(srcPath)
}

func gzipFileAtomic(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpPath := dstPath + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	if _, err := io.Copy(gz, in); err != nil {
		_ = gz.Close()
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := gz.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func recoverFromBak(path string, dst any) bool {
	bakPath := path + ".bak"
	raw, err := os.ReadFile(bakPath)
	if err != nil || len(raw) == 0 {
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false
	}
	fmt.Fprintf(os.Stderr, "store: recovered %s from .bak\n", filepath.Base(path))
	if err := writeFileAtomic(path, raw); err != nil {
		fmt.Fprintf(os.Stderr, "store: restore %s from .bak failed: %v\n", filepath.Base(path), err)
	}
	return true
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if existing, err := os.ReadFile(path); err == nil && len(existing) > 0 && json.Valid(existing) {
		_ = writeFileAtomic(path+".bak", existing)
	}
	return writeFileAtomic(path, data)
}

func writeFileAtomic(path string, data []byte) error {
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
