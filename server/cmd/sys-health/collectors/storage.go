package collectors

import (
	"context"
	"hub/server/internal/model"
	"strings"
	"syscall"
)

type StorageCollector struct {
	Mounts []MountSpec
}

func (c *StorageCollector) Name() string { return "storage" }

func (c *StorageCollector) Entities() []model.Entity {
	out := make([]model.Entity, 0, len(c.Mounts)*4)
	for _, m := range c.Mounts {
		id := cleanId(m.Id)
		if id == "" || strings.TrimSpace(m.Path) == "" {
			continue
		}
		label := strings.TrimSpace(m.Label)
		if label == "" {
			label = m.Id
		}
		prom := "secondary"
		if m.Primary {
			prom = "primary"
		}
		base := "storage." + id
		out = append(out,
			model.Entity{
				Id:         base + ".used_pct",
				Label:      label,
				Type:       "number",
				Access:     "ro",
				Prominence: prom,
				Widget:     "bar",
				Unit:       "%",
				Min:        ptrf(0),
				Max:        ptrf(100),
				Precision:  ptri(1),
				PathLabels: []string{"Storage", label, "Used %"},
			},
			model.Entity{
				Id:         base + ".used_gib",
				Label:      label + " Used",
				Type:       "number",
				Access:     "ro",
				Prominence: "secondary",
				Unit:       "GiB",
				Precision:  ptri(1),
				PathLabels: []string{"Storage", label, "Used GiB"},
			},
			model.Entity{
				Id:         base + ".free_gib",
				Label:      label + " Free",
				Type:       "number",
				Access:     "ro",
				Prominence: "secondary",
				Unit:       "GiB",
				Precision:  ptri(1),
				PathLabels: []string{"Storage", label, "Free GiB"},
			},
			model.Entity{
				Id:         base + ".total_gib",
				Label:      label + " Total",
				Type:       "number",
				Access:     "ro",
				Prominence: "secondary",
				Unit:       "GiB",
				Precision:  ptri(1),
				PathLabels: []string{"Storage", label, "Total GiB"},
			},
		)
	}
	return out
}

func (c *StorageCollector) Collect(_ context.Context) (map[string]any, error) {
	const gib = 1024 * 1024 * 1024
	out := map[string]any{}
	for _, m := range c.Mounts {
		id := cleanId(m.Id)
		path := strings.TrimSpace(m.Path)
		if id == "" || path == "" {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(path, &st); err != nil {
			continue
		}
		bsize := float64(st.Bsize)
		totalBytes := float64(st.Blocks) * bsize
		usedBytes := float64(st.Blocks-st.Bfree) * bsize
		availBytes := float64(st.Bavail) * bsize
		usedPct := 0.0
		if totalBytes > 0 {
			usedPct = (usedBytes / totalBytes) * 100
		}
		base := "storage." + id
		out[base+".used_pct"] = round1(usedPct)
		out[base+".used_gib"] = round1(usedBytes / gib)
		out[base+".free_gib"] = round1(availBytes / gib)
		out[base+".total_gib"] = round1(totalBytes / gib)
	}
	return out, nil
}
