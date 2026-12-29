package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hub/server/internal/model"
	"log"
	"math"
	"net/http"
	"syscall"
	"time"
)

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func ptr(v float64) *float64 { return &v }
func ptri(v int) *int        { return &v }

func statPath(path string) (model.State, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return model.State{}, err
	}
	bsize := float64(st.Bsize)
	totalBytes := float64(st.Blocks) * bsize
	usedBytes := float64(st.Blocks-st.Bfree) * bsize
	availBytes := float64(st.Bavail) * bsize

	usedPct := 0.0
	if totalBytes > 0 {
		usedPct = (usedBytes / totalBytes) * 100
	}
	const gib = 1024 * 1024 * 1024
	return model.State{
		Values: map[string]any{
			"used_pct":  round1(usedPct),
			"used_gib":  round1(usedBytes / gib),
			"free_gib":  round1(availBytes / gib),
			"total_gib": round1(totalBytes / gib),
		},
		UpdatedAtMs: time.Now().UnixMilli(),
	}, nil
}

func newHandler(path string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manifest", func(w http.ResponseWriter, r *http.Request) {
		mf := model.Manifest{
			Id:    "files",
			Name:  "Files",
			Group: "Apps",
			Entities: []model.Entity{
				{
					Id:         "used_pct",
					Label:      "Storage",
					Type:       "number",
					Access:     "ro",
					Prominence: "primary",
					Widget:     "bar",
					Unit:       "%",
					Min:        ptr(0),
					Max:        ptr(100),
					Precision:  ptri(1),
				},
				{
					Id:         "used_gib",
					Label:      "Used",
					Type:       "number",
					Access:     "ro",
					Prominence: "secondary",
					Unit:       "GiB",
					Precision:  ptri(1),
				},
				{
					Id:         "free_gib",
					Label:      "Free",
					Type:       "number",
					Access:     "ro",
					Prominence: "secondary",
					Unit:       "GiB",
					Precision:  ptri(1),
				},
				{
					Id:         "total_gib",
					Label:      "Total",
					Type:       "number",
					Access:     "ro",
					Prominence: "secondary",
					Unit:       "GiB",
					Precision:  ptri(1),
				},
			},
		}
		writeJSON(w, http.StatusOK, mf)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		st, err := statPath(path)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8766", "HTTP listen address")
	path := flag.String("path", "/mnt/data/storage", "Filesystem path to report")
	flag.Parse()

	log.Printf("files-stats listening on http://%s for %s", *listen, *path)
	if err := http.ListenAndServe(*listen, newHandler(*path)); err != nil {
		log.Fatal(fmt.Errorf("serve: %w", err))
	}
}
