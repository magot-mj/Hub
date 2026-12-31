package api

import (
	"context"
	"hub/server/internal/auth"
	"hub/server/internal/registry"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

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
