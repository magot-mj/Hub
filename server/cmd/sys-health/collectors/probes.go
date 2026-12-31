package collectors

import (
	"context"
	"encoding/json"
	"hub/server/internal/model"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const defaultProbeTimeoutMs = 2000

type ProbeSpec struct {
	Id        string         `json:"id"`
	Command   []string       `json:"command"`
	TimeoutMs int            `json:"timeoutMs,omitempty"`
	Entities  []model.Entity `json:"entities"`
}

type ProbeCollector struct {
	Dir string
}

func (c *ProbeCollector) Name() string { return "probes" }

func (c *ProbeCollector) loadSpecs() []ProbeSpec {
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var specs []ProbeSpec
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.Dir, e.Name()))
		if err != nil {
			continue
		}
		var spec ProbeSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			log.Printf("sys-health: invalid probe %s: %v", e.Name(), err)
			continue
		}
		if strings.TrimSpace(spec.Id) == "" || len(spec.Command) == 0 || strings.TrimSpace(spec.Command[0]) == "" {
			continue
		}
		if spec.TimeoutMs <= 0 {
			spec.TimeoutMs = defaultProbeTimeoutMs
		}
		specs = append(specs, spec)
	}
	return specs
}

func (c *ProbeCollector) Entities() []model.Entity {
	var out []model.Entity
	for _, spec := range c.loadSpecs() {
		out = append(out, spec.Entities...)
	}
	return out
}

func (c *ProbeCollector) Collect(ctx context.Context) (map[string]any, error) {
	out := map[string]any{}
	for _, spec := range c.loadSpecs() {
		pctx, cancel := context.WithTimeout(ctx, time.Duration(spec.TimeoutMs)*time.Millisecond)
		cmd := exec.CommandContext(pctx, spec.Command[0], spec.Command[1:]...)
		raw, err := cmd.Output()
		cancel()
		if err != nil {
			log.Printf("sys-health: probe %s failed: %v", spec.Id, err)
			continue
		}
		var vals map[string]any
		if err := json.Unmarshal(raw, &vals); err != nil {
			log.Printf("sys-health: probe %s invalid JSON: %v", spec.Id, err)
			continue
		}
		for k, v := range vals {
			out[k] = v
		}
	}
	return out, nil
}
