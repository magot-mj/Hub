package collectors

import (
	"bufio"
	"context"
	"hub/server/internal/model"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type HostCollector struct{}

func (c *HostCollector) Name() string { return "host" }

func (c *HostCollector) Entities() []model.Entity {
	return []model.Entity{
		{
			Id:         "host.mem_pct",
			Label:      "Memory",
			Type:       "number",
			Access:     "ro",
			Prominence: "secondary",
			Widget:     "bar",
			Unit:       "%",
			Min:        ptrf(0),
			Max:        ptrf(100),
			Precision:  ptri(1),
			PathLabels: []string{"Host", "Memory %"},
		},
		{
			Id:         "host.load_1m",
			Label:      "Load 1m",
			Type:       "number",
			Access:     "ro",
			Prominence: "secondary",
			Precision:  ptri(2),
			PathLabels: []string{"Host", "Load 1m"},
		},
		{
			Id:         "host.cpu_temp_c",
			Label:      "CPU Temp",
			Type:       "number",
			Access:     "ro",
			Prominence: "secondary",
			Unit:       "°C",
			Precision:  ptri(1),
			PathLabels: []string{"Host", "CPU Temp"},
		},
	}
}

func (c *HostCollector) Collect(_ context.Context) (map[string]any, error) {
	out := map[string]any{}
	if pct, ok := readMemUsedPct("/proc/meminfo"); ok {
		out["host.mem_pct"] = round1(pct)
	}
	if load, ok := readLoad1m("/proc/loadavg"); ok {
		out["host.load_1m"] = round2(load)
	}
	if temp, ok := readThermalTempC("/sys/class/thermal"); ok {
		out["host.cpu_temp_c"] = round1(temp)
	}
	return out, nil
}

func readMemUsedPct(path string) (float64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()

	var total, avail float64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, _ = strconv.ParseFloat(fields[1], 64)
		case "MemAvailable:":
			avail, _ = strconv.ParseFloat(fields[1], 64)
		}
	}
	if total <= 0 {
		return 0, false
	}
	return ((total - avail) / total) * 100.0, true
}

func readLoad1m(path string) (float64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func readThermalTempC(thermalDir string) (float64, bool) {
	entries, err := os.ReadDir(thermalDir)
	if err != nil {
		return 0, false
	}
	var best float64
	found := false
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(thermalDir, e.Name(), "temp"))
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || milli <= 0 || milli > 150000 {
			continue
		}
		c := milli / 1000.0
		if !found || c > best {
			best = c
			found = true
		}
	}
	return best, found
}
