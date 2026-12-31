package collectors

import (
	"context"
	"encoding/json"
	"fmt"
	"hub/server/internal/model"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type Collector interface {
	Name() string
	Entities() []model.Entity
	Collect(ctx context.Context) (map[string]any, error)
}

type MountSpec struct {
	Id      string `json:"id"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Primary bool   `json:"primary,omitempty"`
}

type CertSpec struct {
	Id      string `json:"id"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Primary bool   `json:"primary,omitempty"`
}

type BackupSpec struct {
	Id      string `json:"id"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Primary bool   `json:"primary,omitempty"`
}

type Config struct {
	Id         string       `json:"id"`
	Name       string       `json:"name"`
	Group      string       `json:"group"`
	Mounts     []MountSpec  `json:"mounts"`
	Certs      []CertSpec   `json:"certs"`
	Backups    []BackupSpec `json:"backups"`
	EnableHost bool         `json:"enableHost"`
}

func DefaultConfig(homeDir string) Config {
	certPath := filepath.Join(homeDir, ".local", "share", "network", "pki", "tls", "cert.pem")
	return Config{
		Id:    "system",
		Name:  "System",
		Group: "System",
		Mounts: []MountSpec{
			{Id: "data", Label: "Data Storage", Path: "/mnt/data/storage", Primary: true},
			{Id: "root", Label: "Root Disk", Path: "/", Primary: false},
		},
		Certs: []CertSpec{
			{Id: "hub", Label: "TLS Cert", Path: certPath, Primary: true},
		},
		Backups: []BackupSpec{
			{Id: "netlock", Label: "NetLock Backup", Path: "/mnt/data/backup/netlock"},
			{Id: "hub", Label: "Hub Backup", Path: "/mnt/data/backup/hub"},
		},
		EnableHost: true,
	}
}

func LoadOrInitConfig(path, homeDir string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return DefaultConfig(homeDir), nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		cfg := DefaultConfig(homeDir)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return cfg, fmt.Errorf("create config dir: %w", err)
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return cfg, err
		}
		data = append(data, '\n')
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return cfg, fmt.Errorf("write default config: %w", err)
		}
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if strings.TrimSpace(cfg.Id) == "" {
		cfg.Id = "system"
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "System"
	}
	if strings.TrimSpace(cfg.Group) == "" {
		cfg.Group = "System"
	}
	return cfg, nil
}

func BuildCollectors(cfg Config, probesDir string) []Collector {
	list := make([]Collector, 0, 5)
	if len(cfg.Mounts) > 0 {
		list = append(list, &StorageCollector{Mounts: cfg.Mounts})
	}
	if len(cfg.Certs) > 0 {
		list = append(list, &CertCollector{Certs: cfg.Certs})
	}
	if len(cfg.Backups) > 0 {
		list = append(list, &BackupCollector{Backups: cfg.Backups})
	}
	if cfg.EnableHost {
		list = append(list, &HostCollector{})
	}
	if strings.TrimSpace(probesDir) != "" {
		list = append(list, &ProbeCollector{Dir: probesDir})
	}
	return list
}

func ManifestFromCollectors(cfg Config, list []Collector) model.Manifest {
	entities := make([]model.Entity, 0, 16)
	for _, c := range list {
		entities = append(entities, c.Entities()...)
	}
	return model.Manifest{
		Id:       cfg.Id,
		Name:     cfg.Name,
		Group:    cfg.Group,
		Entities: entities,
	}
}

func CollectAll(ctx context.Context, list []Collector) map[string]any {
	out := map[string]any{}
	for _, c := range list {
		vals, err := c.Collect(ctx)
		if err != nil {
			log.Printf("sys-health: collector %s failed: %v", c.Name(), err)
			continue
		}
		for k, v := range vals {
			out[k] = v
		}
	}
	return out
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func ptrf(v float64) *float64 { return &v }
func ptri(v int) *int         { return &v }

func cleanId(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
