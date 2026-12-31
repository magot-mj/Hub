package collectors

import (
	"context"
	"hub/server/internal/model"
	"os"
	"strings"
	"time"
)

type BackupCollector struct {
	Backups []BackupSpec
	NowFn   func() time.Time
}

func (c *BackupCollector) Name() string { return "backup" }

func (c *BackupCollector) Entities() []model.Entity {
	out := make([]model.Entity, 0, len(c.Backups))
	for _, spec := range c.Backups {
		id := cleanId(spec.Id)
		if id == "" || strings.TrimSpace(spec.Path) == "" {
			continue
		}
		label := strings.TrimSpace(spec.Label)
		if label == "" {
			label = spec.Id
		}
		prom := "secondary"
		if spec.Primary {
			prom = "primary"
		}
		out = append(out, model.Entity{
			Id:         "backup." + id + ".age_hours",
			Label:      label,
			Type:       "number",
			Access:     "ro",
			Prominence: prom,
			Unit:       "h",
			Precision:  ptri(1),
			PathLabels: []string{"Backups", label, "Age Hours"},
		})
	}
	return out
}

func (c *BackupCollector) Collect(_ context.Context) (map[string]any, error) {
	now := time.Now()
	if c.NowFn != nil {
		now = c.NowFn()
	}
	out := map[string]any{}
	for _, spec := range c.Backups {
		id := cleanId(spec.Id)
		path := strings.TrimSpace(spec.Path)
		if id == "" || path == "" {
			continue
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		var newest time.Time
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
		if newest.IsZero() {
			continue
		}
		age := now.Sub(newest).Hours()
		if age < 0 {
			age = 0
		}
		out["backup."+id+".age_hours"] = round1(age)
	}
	return out, nil
}
