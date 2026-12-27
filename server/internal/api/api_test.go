package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"hub/server/internal/auth"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/registry"
	"hub/server/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	loopbackPeer = "127.0.0.1:50000"
	trustedPeer  = "100.88.65.106:50000"
	phonePeer    = "100.108.84.113:50000"
	lanPeer      = "192.168.0.50:50000"
)

func newTestAPI(t *testing.T) (*Server, *store.JSONStore, *broker.HubBroker, *registry.Manager) {
	t.Helper()
	st, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	cfg, err := st.LoadConfig("America/Vancouver")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.TrustedAdminNodes = []string{"idea-s3"}
	cfg.PublicURL = "https://hub.mgt.home"

	guard := auth.NewGuard(cfg.AdminToken, cfg.TrustedAdminNodes, func(addr string) string {
		if addr == trustedPeer {
			return "idea-s3"
		}
		return ""
	})
	br := broker.New()
	mgr := registry.NewManager(st, br)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		mgr.Stop()
	})
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("registry Start: %v", err)
	}

	srv, err := NewServer(cfg, st, guard, mgr, br, func() int64 { return 1700000000000 })
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, st, br, mgr
}

func TestStaticHeadersLANBlockAndHTTPRedirect(t *testing.T) {
	srv, _, _, _ := newTestAPI(t)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = trustedPeer
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("unexpected security headers: %+v", rec.Header())
	}

	lanReq := httptest.NewRequest(http.MethodGet, "/", nil)
	lanReq.RemoteAddr = lanPeer
	lanRec := httptest.NewRecorder()
	h.ServeHTTP(lanRec, lanReq)
	if lanRec.Code != http.StatusForbidden {
		t.Fatalf("LAN GET / = %d, want 403", lanRec.Code)
	}

	redirReq := httptest.NewRequest(http.MethodGet, "/test?a=1", nil)
	redirReq.RemoteAddr = trustedPeer
	redirRec := httptest.NewRecorder()
	srv.RedirectHandler().ServeHTTP(redirRec, redirReq)
	if redirRec.Code != http.StatusPermanentRedirect || redirRec.Header().Get("Location") != "https://hub.mgt.home/test?a=1" {
		t.Fatalf("redirect = %d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}
}

func TestClassBProxyStripsSpoofedActorAndInjectsVerified(t *testing.T) {
	var mu sync.Mutex
	var gotHubActor, gotNetLockActor, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		mu.Lock()
		gotHubActor = r.Header.Get(auth.ActorHeader)
		gotNetLockActor = r.Header.Get("X-NetLock-Actor")
		gotPath = r.URL.Path
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv, st, _, mgr := newTestAPI(t)
	if err := st.SaveModule(model.ModuleConfig{
		ID:       "netlock",
		Class:    "app",
		Endpoint: upstream.URL,
		UIMode:   "esmodule",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("SaveModule: %v", err)
	}
	if err := mgr.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/apps/netlock/v2/admin/status", nil)
	req.RemoteAddr = trustedPeer
	req.Header.Set(auth.ActorHeader, "evil-spoof")
	req.Header.Set("X-NetLock-Actor", "evil-spoof")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	mu.Lock()
	hubActor, nlActor, path := gotHubActor, gotNetLockActor, gotPath
	mu.Unlock()

	if path != "/v2/admin/status" {
		t.Fatalf("upstream path = %q, want /v2/admin/status", path)
	}
	if hubActor != "hub:ts:idea-s3" || nlActor != "hub:ts:idea-s3" {
		t.Fatalf("actors = (%q, %q), want hub:ts:idea-s3", hubActor, nlActor)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status = %d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v2/admin/status" {
		t.Fatalf("upstream path = %q, want /v2/admin/status", gotPath)
	}
	if gotHubActor != "hub:ts:idea-s3" || gotNetLockActor != "hub:ts:idea-s3" {
		t.Fatalf("actors = (%q, %q), want hub:ts:idea-s3", gotHubActor, gotNetLockActor)
	}
}

func TestSSEEventsSnapshotAndLiveDelta(t *testing.T) {
	srv, _, br, _ := newTestAPI(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Content-Type = %q", resp.Header.Get("Content-Type"))
	}

	sc := bufio.NewScanner(resp.Body)
	readEvent := func() (string, string) {
		var ev, data string
		for sc.Scan() {
			line := sc.Text()
			if line == "" && ev != "" {
				return ev, data
			}
			if v, ok := strings.CutPrefix(line, "event:"); ok {
				ev = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "data:"); ok {
				data = strings.TrimSpace(v)
			}
		}
		t.Fatalf("SSE stream ended early: %v", sc.Err())
		return "", ""
	}

	ev1, _ := readEvent()
	if ev1 != "snapshot" {
		t.Fatalf("first event = %q, want snapshot", ev1)
	}

	br.Publish(broker.Event{Type: "state", Data: map[string]any{"moduleId": "rgb"}})
	ev2, data2 := readEvent()
	if ev2 != "state" || !strings.Contains(data2, `"rgb"`) {
		t.Fatalf("second event = (%q, %q)", ev2, data2)
	}
}

func TestModuleAddCommandAndAudit(t *testing.T) {
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			_ = json.NewEncoder(w).Encode(model.Manifest{ID: "lamp", Name: "Lamp"})
		case "/state":
			_ = json.NewEncoder(w).Encode(model.State{Values: map[string]any{"power": false}})
		case "/events":
			http.NotFound(w, r)
		case "/command":
			var req model.CommandRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(model.CommandResult{
				Ok:      true,
				Outcome: "applied",
				State:   model.State{Values: map[string]any{"power": req.Value}},
			})
		}
	}))
	defer devSrv.Close()

	srv, _, _, _ := newTestAPI(t)
	h := srv.Handler()

	addBody, _ := json.Marshal(model.ModuleConfig{ID: "lamp", Class: "device", Endpoint: devSrv.URL, Enabled: true})
	addReq := httptest.NewRequest(http.MethodPost, "/api/modules", bytes.NewReader(addBody))
	addReq.RemoteAddr = loopbackPeer
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)
	if addRec.Code != http.StatusOK {
		t.Fatalf("POST /api/modules = %d body=%s", addRec.Code, addRec.Body.String())
	}

	cmdBody, _ := json.Marshal(model.CommandRequest{Entity: "power", Value: true})
	cmdReq := httptest.NewRequest(http.MethodPost, "/api/modules/lamp/command", bytes.NewReader(cmdBody))
	cmdReq.RemoteAddr = trustedPeer
	cmdRec := httptest.NewRecorder()
	h.ServeHTTP(cmdRec, cmdReq)
	if cmdRec.Code != http.StatusOK {
		t.Fatalf("POST command = %d body=%s", cmdRec.Code, cmdRec.Body.String())
	}

	auditReq := httptest.NewRequest(http.MethodGet, "/api/audit?module=lamp&limit=5", nil)
	auditReq.RemoteAddr = loopbackPeer
	auditRec := httptest.NewRecorder()
	h.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), `"hub:ts:idea-s3"`) {
		t.Fatalf("audit = %d body=%s", auditRec.Code, auditRec.Body.String())
	}
}
