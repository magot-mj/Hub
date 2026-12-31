package collectors

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"hub/server/internal/model"
	"os"
	"strings"
	"time"
)

type CertCollector struct {
	Certs []CertSpec
	NowFn func() time.Time
}

func (c *CertCollector) Name() string { return "cert" }

func (c *CertCollector) Entities() []model.Entity {
	out := make([]model.Entity, 0, len(c.Certs))
	for _, spec := range c.Certs {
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
			Id:         "cert." + id + ".days_left",
			Label:      label,
			Type:       "number",
			Access:     "ro",
			Prominence: prom,
			Unit:       "d",
			Precision:  ptri(1),
			PathLabels: []string{"Certs", label, "Days Left"},
		})
	}
	return out
}

func (c *CertCollector) Collect(_ context.Context) (map[string]any, error) {
	now := time.Now()
	if c.NowFn != nil {
		now = c.NowFn()
	}
	out := map[string]any{}
	for _, spec := range c.Certs {
		id := cleanId(spec.Id)
		path := strings.TrimSpace(spec.Path)
		if id == "" || path == "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		block, _ := pem.Decode(raw)
		if block == nil {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		daysLeft := cert.NotAfter.Sub(now).Hours() / 24.0
		out["cert."+id+".days_left"] = round1(daysLeft)
	}
	return out, nil
}
