package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hub/server/internal/auth"
	"hub/server/internal/automation"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/registry"
	"hub/server/internal/store"
	"hub/server/internal/web"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBodyBytes    = 1 << 20
	shutdownTimeout = 5 * time.Second
	ssePingInterval = 25 * time.Second
)

type Server struct {
	cfg      *model.ServerConfig
	store    store.Store
	guard    auth.Guard
	registry registry.Registry
	engine   automation.Engine
	broker   broker.Broker
	nowFn    func() int64
	mux      *http.ServeMux
	vhosts   map[string]string
}

func NewServer(
	cfg *model.ServerConfig,
	st store.Store,
	guard auth.Guard,
	reg registry.Registry,
	eng automation.Engine,
	br broker.Broker,
	nowFn func() int64,
) (*Server, error) {
	if cfg == nil || st == nil || guard == nil || reg == nil || br == nil {
		return nil, errors.New("server dependencies cannot be nil")
	}
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}
	vhosts := make(map[string]string, len(cfg.Vhosts))
	for _, vh := range cfg.Vhosts {
		host := strings.ToLower(strings.TrimSpace(vh.Host))
		ep := strings.TrimSpace(vh.Endpoint)
		if host != "" && ep != "" {
			vhosts[host] = ep
		}
	}
	s := &Server{
		cfg:      cfg,
		store:    st,
		guard:    guard,
		registry: reg,
		engine:   eng,
		broker:   br,
		nowFn:    nowFn,
		mux:      http.NewServeMux(),
		vhosts:   vhosts,
	}
	s.registerRoutes()
	return s, nil
}

func hostOnly(rawHost string) string {
	host := strings.ToLower(strings.TrimSpace(rawHost))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}

func (s *Server) publicURL() string {
	pub := strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/")
	if pub == "" {
		pub = "https://hub.mgt.home"
	}
	return pub
}

func (s *Server) sessionCookieDomain(r *http.Request) string {
	if len(s.vhosts) == 0 || r == nil || r.TLS == nil {
		return ""
	}
	reqHost := hostOnly(r.Host)
	if reqHost == "" || net.ParseIP(reqHost) != nil {
		return ""
	}
	pubURL, err := url.Parse(s.publicURL())
	if err != nil {
		return ""
	}
	pubHost := hostOnly(pubURL.Host)
	parts := strings.Split(pubHost, ".")
	if len(parts) < 3 {
		return ""
	}
	parent := strings.Join(parts[1:], ".")
	if reqHost == parent || strings.HasSuffix(reqHost, "."+parent) {
		return parent
	}
	return ""
}

func (s *Server) Handler() http.Handler {
	if len(s.vhosts) == 0 {
		return s.mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := hostOnly(r.Host)
		if target, ok := s.vhosts[host]; ok {
			r = s.guard.WithResolvedPeer(r)
			if status, err := s.guard.CheckAdmin(r); status != 0 {
				if status == http.StatusUnauthorized && r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
					http.Redirect(w, r, s.publicURL()+"/", http.StatusFound)
					return
				}
				writeError(w, status, err.Error())
				return
			}
			if status, err := s.guard.CheckSameOrigin(auth.WithProxiedApp(r)); status != 0 {
				writeError(w, status, err.Error())
				return
			}
			s.proxyToEndpoint(w, r, target, r.URL.Path, "")
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) RedirectHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, err := s.guard.CheckPeer(r); status != 0 {
			writeError(w, status, err.Error())
			return
		}
		if host := hostOnly(r.Host); host != "" {
			if _, ok := s.vhosts[host]; ok {
				http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
				return
			}
		}
		http.Redirect(w, r, s.publicURL()+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	})
}

func (s *Server) registerRoutes() {
	webHandler := web.Handler()
	s.mux.HandleFunc("GET /{$}", s.requirePeer(webHandler.ServeHTTP))
	s.mux.HandleFunc("GET /assets/{path...}", s.requirePeer(webHandler.ServeHTTP))
	s.mux.HandleFunc("GET /health", s.requirePeer(s.handleHealth))

	s.mux.HandleFunc("GET /api/session", s.requirePeer(s.handleSession))
	s.mux.HandleFunc("POST /api/login", s.requirePeer(s.handleLogin))
	s.mux.HandleFunc("POST /api/logout", s.requirePeer(s.handleLogout))

	s.mux.HandleFunc("GET /api/snapshot", s.requireAdmin(s.handleSnapshot))
	s.mux.HandleFunc("GET /api/events", s.requireAdmin(s.handleEvents))
	s.mux.HandleFunc("POST /api/reload", s.requireAdmin(s.handleReload))

	s.mux.HandleFunc("POST /api/modules/probe", s.requireAdmin(s.handleProbeModule))
	s.mux.HandleFunc("POST /api/modules", s.requireAdmin(s.handleAddModule))
	s.mux.HandleFunc("DELETE /api/modules/{id}", s.requireAdmin(s.handleDeleteModule))
	s.mux.HandleFunc("POST /api/modules/{id}/command", s.requireAdmin(s.handleCommand))

	s.mux.HandleFunc("GET /api/audit", s.requireAdmin(s.handleAudit))
	s.mux.HandleFunc("PUT /api/ui", s.requireAdmin(s.handleSaveUI))

	s.mux.HandleFunc("PUT /api/automations", s.requireAdmin(s.handleSaveAutomations))
	s.mux.HandleFunc("GET /api/automations/runs", s.requireAdmin(s.handleActiveRuns))
	s.mux.HandleFunc("DELETE /api/automations/runs", s.requireAdmin(s.handleCancelAllScenes))
	s.mux.HandleFunc("POST /api/scenes/{id}/run", s.requireAdmin(s.handleRunScene))
	s.mux.HandleFunc("DELETE /api/scenes/{id}/run", s.requireAdmin(s.handleCancelScene))

	s.mux.HandleFunc("/api/apps/{id}", s.requireAdmin(s.handleAppRedirect))
	s.mux.HandleFunc("/api/apps/{id}/{rest...}", s.requireAdmin(s.handleAppProxy))
}

func (s *Server) Run(ctx context.Context) error {
	type listenerSpec struct {
		addr    string
		handler http.Handler
		tls     bool
	}
	var specs []listenerSpec
	if addr := strings.TrimSpace(s.cfg.ListenLocal); addr != "" {
		specs = append(specs, listenerSpec{addr: addr, handler: s.Handler(), tls: false})
	}
	if addr := strings.TrimSpace(s.cfg.ListenHTTPS); addr != "" {
		specs = append(specs, listenerSpec{addr: addr, handler: s.Handler(), tls: true})
	}
	if addr := strings.TrimSpace(s.cfg.ListenHTTP); addr != "" {
		specs = append(specs, listenerSpec{addr: addr, handler: s.RedirectHandler(), tls: false})
	}
	if len(specs) == 0 {
		return errors.New("at least one listen address is required")
	}

	type activeListener struct {
		ln   net.Listener
		spec listenerSpec
	}
	listeners := make([]activeListener, 0, len(specs))
	for _, sp := range specs {
		ln, err := net.Listen("tcp", sp.addr)
		if err != nil {
			for _, open := range listeners {
				_ = open.ln.Close()
			}
			return fmt.Errorf("listen %s: %w", sp.addr, err)
		}
		listeners = append(listeners, activeListener{ln: ln, spec: sp})
	}

	servers := make([]*http.Server, 0, len(listeners))
	errCh := make(chan error, len(listeners))
	var wg sync.WaitGroup

	for _, entry := range listeners {
		httpSrv := &http.Server{
			Handler:           entry.spec.handler,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		servers = append(servers, httpSrv)

		wg.Add(1)
		go func(srv *http.Server, ln net.Listener, useTLS bool) {
			defer wg.Done()
			var err error
			if useTLS {
				err = srv.ServeTLS(ln, s.cfg.TLSCertPath, s.cfg.TLSKeyPath)
			} else {
				err = srv.Serve(ln)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}(httpSrv, entry.ln, entry.spec.tls)
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		_ = srv.Shutdown(shutdownCtx)
	}
	wg.Wait()
	return runErr
}

func (s *Server) requirePeer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if status, err := s.guard.CheckPeer(r); status != 0 {
			writeError(w, status, err.Error())
			return
		}
		next(w, r)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r = s.guard.WithResolvedPeer(r)
		if status, err := s.guard.CheckAdmin(r); status != 0 {
			writeError(w, status, err.Error())
			return
		}
		if status, err := s.guard.CheckSameOrigin(r); status != 0 {
			writeError(w, status, err.Error())
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"serverTimeMs": s.nowFn(),
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	r = s.guard.WithResolvedPeer(r)
	authed, tier := s.guard.SessionInfo(r)
	resp := map[string]any{
		"authenticated":      authed,
		"tier":               tier,
		"passwordConfigured": s.guard.PasswordConfigured(),
	}
	if authed {
		resp["actor"] = s.guard.ActorLabel(r)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	r = s.guard.WithResolvedPeer(r)
	if status, err := s.guard.CheckSameOrigin(r); status != 0 {
		writeError(w, status, err.Error())
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tok, status, err := s.guard.LoginWithPassword(r, req.Password)
	if status != 0 {
		writeError(w, status, err.Error())
		return
	}
	dom := s.sessionCookieDomain(r)
	http.SetCookie(w, auth.NewSessionCookieWithDomain(tok, dom, r.TLS != nil, int(auth.SessionTTL.Seconds())))
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":      true,
		"tier":               "session",
		"actor":              s.guard.ActorLabel(r),
		"passwordConfigured": true,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	r = s.guard.WithResolvedPeer(r)
	if status, err := s.guard.CheckSameOrigin(r); status != 0 {
		writeError(w, status, err.Error())
		return
	}
	s.guard.Logout(r)
	http.SetCookie(w, auth.NewSessionCookieWithDomain("", s.sessionCookieDomain(r), r.TLS != nil, -1))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) buildSnapshot() map[string]any {
	regSnap := s.registry.Snapshot()
	auto, _ := s.store.LoadAutomations()
	ui, _ := s.store.LoadUI()
	runs := []automation.RunInfo{}
	if s.engine != nil {
		runs = s.engine.ActiveRuns()
	}
	return map[string]any{
		"serverTimeMs": s.nowFn(),
		"modules":      regSnap.Modules,
		"loadErrors":   regSnap.LoadErrors,
		"automations":  auto,
		"activeRuns":   runs,
		"ui":           ui,
	}
}

func (s *Server) handleSnapshot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.broker.Subscribe(64)
	defer unsub()

	if err := writeSSE(w, "snapshot", s.buildSnapshot()); err != nil {
		return
	}
	flusher.Flush()

	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeSSE(w, ev.Type, ev.Data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	if err := s.registry.Reload(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if s.engine != nil {
		if err := s.engine.Reload(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	_ = s.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: s.nowFn(),
		Actor:       s.guard.ActorLabel(r),
		Action:      "reload",
		Outcome:     "applied",
		Detail:      "Reloaded modules.d and automations",
	}})
	s.broker.Publish(broker.Event{Type: "snapshot", Data: s.buildSnapshot()})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleProbeModule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint    string `json:"endpoint"`
		BearerToken string `json:"bearerToken"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	manifest, err := s.registry.Probe(r.Context(), req.Endpoint, req.BearerToken)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, manifest)
}

func (s *Server) handleAddModule(w http.ResponseWriter, r *http.Request) {
	var mod model.ModuleConfig
	if err := decodeJSON(w, r, &mod); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveModule(mod); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.registry.Reload(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: s.nowFn(),
		Actor:       s.guard.ActorLabel(r),
		ModuleId:    mod.Id,
		Action:      "module_save",
		Outcome:     "applied",
		Detail:      mod.Endpoint,
	}})
	s.broker.Publish(broker.Event{Type: "snapshot", Data: s.buildSnapshot()})
	writeJSON(w, http.StatusOK, mod)
}

func (s *Server) handleDeleteModule(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.store.DeleteModule(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.registry.Reload(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: s.nowFn(),
		Actor:       s.guard.ActorLabel(r),
		ModuleId:    id,
		Action:      "module_delete",
		Outcome:     "applied",
	}})
	s.broker.Publish(broker.Event{Type: "snapshot", Data: s.buildSnapshot()})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req model.CommandRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor := s.guard.ActorLabel(r)
	req.Actor = actor

	res, _ := s.registry.Command(r.Context(), id, req)
	detail := req.Entity
	if req.Value != nil {
		detail = fmt.Sprintf("%s=%v", req.Entity, req.Value)
	}
	if res.Reason != "" {
		detail += " (" + res.Reason + ")"
	}
	_ = s.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: s.nowFn(),
		Actor:       actor,
		ModuleId:    id,
		Action:      "command",
		Outcome:     res.Outcome,
		Detail:      detail,
	}})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	moduleId := strings.TrimSpace(r.URL.Query().Get("module"))
	limit := 80
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if n > 500 {
			n = 500
		}
		limit = n
	}
	events, err := s.store.ReadAuditTail(moduleId, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleSaveUI(w http.ResponseWriter, r *http.Request) {
	var ui model.UIConfig
	if err := decodeJSON(w, r, &ui); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveUI(&ui); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broker.Publish(broker.Event{Type: "snapshot", Data: s.buildSnapshot()})
	writeJSON(w, http.StatusOK, ui)
}

func (s *Server) handleSaveAutomations(w http.ResponseWriter, r *http.Request) {
	var auto model.Automations
	if err := decodeJSON(w, r, &auto); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if auto.Scenes == nil {
		auto.Scenes = []model.Scene{}
	}
	if auto.Schedules == nil {
		auto.Schedules = []model.Schedule{}
	}
	if auto.Rules == nil {
		auto.Rules = []model.Rule{}
	}
	if err := automation.Validate(&auto); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveAutomations(&auto); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.engine != nil {
		if err := s.engine.Reload(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	_ = s.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: s.nowFn(),
		Actor:       s.guard.ActorLabel(r),
		Action:      "automations_save",
		Outcome:     "applied",
		Detail:      fmt.Sprintf("%d scenes, %d schedules, %d rules", len(auto.Scenes), len(auto.Schedules), len(auto.Rules)),
	}})
	s.broker.Publish(broker.Event{Type: "snapshot", Data: s.buildSnapshot()})
	writeJSON(w, http.StatusOK, auto)
}

func (s *Server) handleActiveRuns(w http.ResponseWriter, _ *http.Request) {
	runs := []automation.RunInfo{}
	if s.engine != nil {
		runs = s.engine.ActiveRuns()
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleRunScene(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "automation engine unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	info, err := s.engine.RunScene(r.Context(), id, s.guard.ActorLabel(r))
	if errors.Is(err, automation.ErrSceneNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleCancelScene(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "automation engine unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	cancelled := s.engine.CancelScene(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) handleCancelAllScenes(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "automation engine unavailable")
		return
	}
	n := s.engine.CancelAll()
	if n > 0 {
		_ = s.store.AppendAudit([]model.AuditEvent{{
			TimestampMs: s.nowFn(),
			Actor:       s.guard.ActorLabel(r),
			Action:      "scenes_cancel_all",
			Outcome:     "applied",
			Detail:      fmt.Sprintf("cancelled %d active run(s)", n),
		}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": n})
}

func (s *Server) handleAppRedirect(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	http.Redirect(w, r, "/api/apps/"+url.PathEscape(id)+"/", http.StatusMovedPermanently)
}

func (s *Server) handleAppProxy(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	mod, ok := s.registry.GetModule(id)
	if !ok || mod.Config.Class != "app" || !mod.Config.Enabled {
		writeError(w, http.StatusNotFound, "app module not found")
		return
	}

	targetPath := "/" + strings.TrimPrefix(r.PathValue("rest"), "/")
	if mod.Config.KeepPrefix {
		targetPath = r.URL.Path
	}
	s.proxyToEndpoint(w, r, mod.Config.Endpoint, targetPath, mod.Config.BearerToken)
}

func (s *Server) proxyToEndpoint(w http.ResponseWriter, r *http.Request, endpoint, targetPath, bearer string) {
	dialer := &net.Dialer{Timeout: registry.DefaultDialTimeout}
	tr := &http.Transport{DialContext: dialer.DialContext}

	var targetURL *url.URL
	var err error
	if sock, ok := strings.CutPrefix(strings.TrimSpace(endpoint), "unix://"); ok {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", sock)
		}
		targetURL, _ = url.Parse("http://unix")
	} else {
		targetURL, err = url.Parse(strings.TrimSpace(endpoint))
		if err != nil {
			writeError(w, http.StatusBadGateway, "invalid app endpoint")
			return
		}
	}

	actor := s.guard.ActorLabel(r)
	proxy := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.SetXForwarded()
			pr.Out.URL.Path = targetPath
			pr.Out.URL.RawPath = ""
			pr.Out.Host = targetURL.Host
			// Hub already verified auth + same-origin CSRF; strip browser/spoofable headers.
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Del("Sec-Fetch-Site")
			pr.Out.Header.Del(auth.ActorHeader)
			pr.Out.Header.Del("X-NetLock-Actor")
			pr.Out.Header.Set(auth.ActorHeader, actor)
			pr.Out.Header.Set("X-NetLock-Actor", actor)
			if bearer != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+bearer)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadGateway, "upstream unavailable: "+err.Error())
		},
	}
	proxy.ServeHTTP(w, r)
}

func writeSSE(w io.Writer, event string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	return err
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode response"}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
