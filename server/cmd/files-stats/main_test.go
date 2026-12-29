package main

import (
	"encoding/json"
	"hub/server/internal/model"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFilesStatsEndpoints(t *testing.T) {
	h := newHandler("/tmp")

	// Manifest
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, want 200", rec.Code)
	}
	var mf model.Manifest
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatalf("manifest json: %v", err)
	}
	if mf.Id != "files" || len(mf.Entities) != 4 {
		t.Fatalf("unexpected manifest: %+v", mf)
	}

	// State
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d, want 200", rec.Code)
	}
	var st model.State
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("state json: %v", err)
	}
	usedPct, ok := st.Values["used_pct"].(float64)
	if !ok || usedPct < 0 || usedPct > 100 {
		t.Fatalf("used_pct = %v, want 0..100", st.Values["used_pct"])
	}
	totalGiB, ok := st.Values["total_gib"].(float64)
	if !ok || totalGiB <= 0 {
		t.Fatalf("total_gib = %v, want > 0", st.Values["total_gib"])
	}

	// Events -> 404 (polling fallback)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("events status = %d, want 404", rec.Code)
	}
}
