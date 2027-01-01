package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"hub/server/internal/auth"
	"hub/server/internal/automation"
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
	eng := automation.NewManager(st, mgr, br, cfg.Timezone, nil)
	mgr.SetStateChangeHandler(eng.OnStateChange)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		eng.Stop()
		mgr.Stop()
	})
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("registry Start: %v", err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("automation Start: %v", err)
	}

	srv, err := NewServer(cfg, st, guard, mgr, eng, br, func() int64 { return 1700000000000 })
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
	if redirRec.Code != http.StatusTemporaryRedirect || redirRec.Header().Get("Location") != "https://hub.mgt.home/test?a=1" {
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
		Id:       "netlock",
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

	br.Publish(broker.Event{Type: "state", Data: map[string]any{"moduleId": "rgb-wol"}})
	ev2, data2 := readEvent()
	if ev2 != "state" || !strings.Contains(data2, `"rgb-wol"`) {
		t.Fatalf("second event = (%q, %q)", ev2, data2)
	}
}

func TestModuleAddCommandAndAudit(t *testing.T) {
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			_ = json.NewEncoder(w).Encode(model.Manifest{Id: "lamp", Name: "Lamp"})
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

	addBody, _ := json.Marshal(model.ModuleConfig{Id: "lamp", Class: "device", Endpoint: devSrv.URL, Enabled: true})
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

func TestVhostRoutingRedirectAndSessionAuth(t *testing.T) {
	var mu sync.Mutex
	var gotMethod, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotMethod = r.Method
		gotPath = r.URL.Path
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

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
	cfg.Vhosts = []model.VhostTarget{
		{Host: "files.mgt.home", Endpoint: upstream.URL},
	}

	pwHash, err := auth.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	guard := auth.NewGuard(cfg.AdminToken, cfg.TrustedAdminNodes, func(string) string { return "" })
	guard.SetPasswordHash(pwHash)
	br := broker.New()
	mgr := registry.NewManager(st, br)
	srv, err := NewServer(cfg, st, guard, mgr, nil, br, func() int64 { return 1700000000000 })
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// HTTP -> HTTPS redirect preserves vhost host and falls back to PublicURL for unknown hosts.
	vhRedirReq := httptest.NewRequest(http.MethodGet, "/foo?x=1", nil)
	vhRedirReq.Host = "files.mgt.home"
	vhRedirReq.RemoteAddr = phonePeer
	vhRedirRec := httptest.NewRecorder()
	srv.RedirectHandler().ServeHTTP(vhRedirRec, vhRedirReq)
	if vhRedirRec.Code != http.StatusTemporaryRedirect || vhRedirRec.Header().Get("Location") != "https://files.mgt.home/foo?x=1" {
		t.Fatalf("vhost redirect = %d loc=%q", vhRedirRec.Code, vhRedirRec.Header().Get("Location"))
	}

	unkRedirReq := httptest.NewRequest(http.MethodGet, "/bar?y=2", nil)
	unkRedirReq.Host = "opti.mgt.home"
	unkRedirReq.RemoteAddr = phonePeer
	unkRedirRec := httptest.NewRecorder()
	srv.RedirectHandler().ServeHTTP(unkRedirRec, unkRedirReq)
	if unkRedirRec.Code != http.StatusTemporaryRedirect || unkRedirRec.Header().Get("Location") != "https://hub.mgt.home/bar?y=2" {
		t.Fatalf("unknown redirect = %d loc=%q", unkRedirRec.Code, unkRedirRec.Header().Get("Location"))
	}

	// Unauthenticated browser GET on vhost redirects to Hub login.
	unauthReq := httptest.NewRequest(http.MethodGet, "/", nil)
	unauthReq.Host = "files.mgt.home"
	unauthReq.RemoteAddr = phonePeer
	unauthReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusFound || unauthRec.Header().Get("Location") != "https://hub.mgt.home/" {
		t.Fatalf("unauth vhost GET = %d loc=%q", unauthRec.Code, unauthRec.Header().Get("Location"))
	}

	// Login over TLS on hub.mgt.home sets Domain=mgt.home session cookie.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"password":"correct-horse-battery"}`))
	loginReq.Host = "hub.mgt.home"
	loginReq.RemoteAddr = phonePeer
	loginReq.TLS = &tls.ConnectionState{}
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	var sessCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == auth.SessionCookieName && c.Domain == "mgt.home" && c.Value != "" {
			sessCookie = c
		}
	}
	if sessCookie == nil || sessCookie.Domain != "mgt.home" {
		t.Fatalf("session cookie = %+v, want Domain=mgt.home", sessCookie)
	}

	// Session cookie works on files.mgt.home for GET and same-origin POST without X-Hub-UI.
	getReq := httptest.NewRequest(http.MethodGet, "/api/apps/files/", nil)
	getReq.Host = "files.mgt.home"
	getReq.RemoteAddr = phonePeer
	getReq.AddCookie(sessCookie)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("vhost GET = %d body=%s", getRec.Code, getRec.Body.String())
	}
	mu.Lock()
	if gotMethod != http.MethodGet || gotPath != "/api/apps/files/" {
		mu.Unlock()
		t.Fatalf("upstream got (%q, %q), want (GET, /api/apps/files/)", gotMethod, gotPath)
	}
	mu.Unlock()

	postReq := httptest.NewRequest(http.MethodPost, "/api/apps/files/api/login", nil)
	postReq.Host = "files.mgt.home"
	postReq.RemoteAddr = phonePeer
	postReq.Header.Set("Origin", "https://files.mgt.home")
	postReq.AddCookie(sessCookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("vhost same-origin POST = %d body=%s", postRec.Code, postRec.Body.String())
	}

	// Cross-origin POST with valid session cookie is rejected.
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/apps/files/api/login", nil)
	csrfReq.Host = "files.mgt.home"
	csrfReq.RemoteAddr = phonePeer
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.AddCookie(sessCookie)
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("vhost cross-origin POST = %d, want 403", csrfRec.Code)
	}
}

func TestAutomationsSaveRunAndCancelAPI(t *testing.T) {
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			_ = json.NewEncoder(w).Encode(model.Manifest{Id: "lamp", Name: "Lamp"})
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
				State:   model.State{Values: map[string]any{req.Entity: req.Value}},
			})
		}
	}))
	defer devSrv.Close()

	srv, st, _, mgr := newTestAPI(t)
	_ = st.SaveModule(model.ModuleConfig{Id: "lamp", Class: "device", Endpoint: devSrv.URL, Enabled: true})
	_ = mgr.Reload()
	h := srv.Handler()

	// Invalid schedule time -> 400
	badReq := httptest.NewRequest(http.MethodPut, "/api/automations", strings.NewReader(`{"schedules":[{"id":"s1","days":[1],"time":"99:00","target":"lamp.power"}]}`))
	badReq.RemoteAddr = loopbackPeer
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad PUT /api/automations = %d, want 400", badRec.Code)
	}

	// Valid timed scene -> 200
	goodBody := `{"scenes":[{"id":"evening","name":"Evening","steps":[{"target":"lamp.power","value":true,"delayMs":0},{"target":"lamp.brightness","value":40,"delayMs":60000}]}]}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/automations", strings.NewReader(goodBody))
	putReq.RemoteAddr = loopbackPeer
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/automations = %d body=%s", putRec.Code, putRec.Body.String())
	}

	// Run scene -> step 0 applied, step 1 waiting -> 1 active run
	runReq := httptest.NewRequest(http.MethodPost, "/api/scenes/evening/run", nil)
	runReq.RemoteAddr = trustedPeer
	runRec := httptest.NewRecorder()
	h.ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusOK || !strings.Contains(runRec.Body.String(), `"completedSteps":1`) {
		t.Fatalf("POST run = %d body=%s", runRec.Code, runRec.Body.String())
	}

	// GET active runs -> 1 run
	runsReq := httptest.NewRequest(http.MethodGet, "/api/automations/runs", nil)
	runsReq.RemoteAddr = loopbackPeer
	runsRec := httptest.NewRecorder()
	h.ServeHTTP(runsRec, runsReq)
	if runsRec.Code != http.StatusOK || !strings.Contains(runsRec.Body.String(), `"sceneId":"evening"`) {
		t.Fatalf("GET runs = %d body=%s", runsRec.Code, runsRec.Body.String())
	}

	// Per-scene cancel -> cancelled: true
	canReq := httptest.NewRequest(http.MethodDelete, "/api/scenes/evening/run", nil)
	canReq.RemoteAddr = loopbackPeer
	canRec := httptest.NewRecorder()
	h.ServeHTTP(canRec, canReq)
	if canRec.Code != http.StatusOK || !strings.Contains(canRec.Body.String(), `"cancelled":true`) {
		t.Fatalf("DELETE scene run = %d body=%s", canRec.Code, canRec.Body.String())
	}

	// Re-run then global cancel-all -> cancelled: 1
	rerunReq := httptest.NewRequest(http.MethodPost, "/api/scenes/evening/run", nil)
	rerunReq.RemoteAddr = loopbackPeer
	h.ServeHTTP(httptest.NewRecorder(), rerunReq)
	allReq := httptest.NewRequest(http.MethodDelete, "/api/automations/runs", nil)
	allReq.RemoteAddr = loopbackPeer
	allRec := httptest.NewRecorder()
	h.ServeHTTP(allRec, allReq)
	if allRec.Code != http.StatusOK || !strings.Contains(allRec.Body.String(), `"cancelled":1`) {
		t.Fatalf("DELETE all runs = %d body=%s", allRec.Code, allRec.Body.String())
	}

	// Missing scene -> 404
	missReq := httptest.NewRequest(http.MethodPost, "/api/scenes/nope/run", nil)
	missReq.RemoteAddr = loopbackPeer
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing scene = %d, want 404", missRec.Code)
	}

	// Template scene + outer combo scene referencing template.
	tplBody := `{"scenes":[{"id":"base","name":"Base","template":true,"steps":[{"target":"lamp.power","value":true}]},{"id":"combo","name":"Combo","steps":[{"sceneId":"base","delayMs":0},{"target":"lamp.brightness","value":30,"delayMs":60000}]}]}`
	tplPut := httptest.NewRequest(http.MethodPut, "/api/automations", strings.NewReader(tplBody))
	tplPut.RemoteAddr = loopbackPeer
	tplPutRec := httptest.NewRecorder()
	h.ServeHTTP(tplPutRec, tplPut)
	if tplPutRec.Code != http.StatusOK {
		t.Fatalf("PUT template automations = %d body=%s", tplPutRec.Code, tplPutRec.Body.String())
	}

	baseRun := httptest.NewRequest(http.MethodPost, "/api/scenes/base/run", nil)
	baseRun.RemoteAddr = loopbackPeer
	baseRunRec := httptest.NewRecorder()
	h.ServeHTTP(baseRunRec, baseRun)
	if baseRunRec.Code != http.StatusBadRequest {
		t.Fatalf("POST template run = %d, want 400 body=%s", baseRunRec.Code, baseRunRec.Body.String())
	}

	comboRun := httptest.NewRequest(http.MethodPost, "/api/scenes/combo/run", nil)
	comboRun.RemoteAddr = loopbackPeer
	comboRunRec := httptest.NewRecorder()
	h.ServeHTTP(comboRunRec, comboRun)
	if comboRunRec.Code != http.StatusOK || !strings.Contains(comboRunRec.Body.String(), `"totalSteps":2`) || !strings.Contains(comboRunRec.Body.String(), `"completedSteps":1`) {
		t.Fatalf("POST combo run = %d body=%s", comboRunRec.Code, comboRunRec.Body.String())
	}
	_ = srv.engine.CancelAll()
}
