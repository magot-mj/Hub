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
	"net/url"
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
