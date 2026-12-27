package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func mockWhois(addr string) string {
	switch addr {
	case "100.88.65.106:50000":
		return "idea-s3"
	case "100.108.84.113:50000":
		return "mgt-s23"
	default:
		return ""
	}
}

func TestCheckAdminTiers(t *testing.T) {
	g := NewGuard("tok-123", []string{"idea-s3"}, mockWhois)

	cases := []struct {
		name   string
		addr   string
		auth   string
		status int
		tier   string
	}{
		{"loopback", "127.0.0.1:50000", "", 0, "loopback"},
		{"trusted whois", "100.88.65.106:50000", "", 0, "trusted"},
		{"untrusted no auth", "100.108.84.113:50000", "", http.StatusUnauthorized, "none"},
		{"tailnet bearer", "100.108.84.113:50000", "Bearer tok-123", 0, "bearer"},
		{"lan rejected", "192.168.0.50:50000", "Bearer tok-123", http.StatusForbidden, "none"},
		{"public rejected", "8.8.8.8:50000", "", http.StatusForbidden, "none"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
			req.RemoteAddr = tc.addr
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			req = g.WithResolvedPeer(req)
			st, _ := g.CheckAdmin(req)
			if st != tc.status {
				t.Fatalf("CheckAdmin status = %d, want %d", st, tc.status)
			}
			_, tier := g.SessionInfo(req)
			if tier != tc.tier {
				t.Fatalf("tier = %q, want %q", tier, tc.tier)
			}
		})
	}
}

func TestPasswordLoginRateLimitAndCookie(t *testing.T) {
	g := NewGuard("", nil, mockWhois)
	hash, err := HashPassword("strong-pass-1")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	g.SetPasswordHash(hash)

	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	g.SetClock(func() time.Time { return now })

	req := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	req.RemoteAddr = "100.108.84.113:50000"

	for i := 0; i < MaxLoginFailures; i++ {
		if _, st, _ := g.LoginWithPassword(req, "wrong-pass"); st != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, st)
		}
	}
	if _, st, _ := g.LoginWithPassword(req, "strong-pass-1"); st != http.StatusTooManyRequests {
		t.Fatalf("expected 429 lockout, got %d", st)
	}

	now = now.Add(LoginLockoutWindow + time.Second)
	tok, st, err := g.LoginWithPassword(req, "strong-pass-1")
	if st != 0 || err != nil || tok == "" {
		t.Fatalf("login after lockout failed: tok=%q st=%d err=%v", tok, st, err)
	}

	c := NewSessionCookie(tok, true, int(SessionTTL.Seconds()))
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags insecure: %+v", c)
	}

	g.Logout(&http.Request{Header: http.Header{"Cookie": {c.String()}}})
	authedReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	authedReq.RemoteAddr = "100.108.84.113:50000"
	authedReq.AddCookie(c)
	if st, _ := g.CheckAdmin(authedReq); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", st)
	}
}

func TestCheckSameOriginAndActorLabels(t *testing.T) {
	g := NewGuard("tok", []string{"idea-s3"}, mockWhois)

	rBad := httptest.NewRequest(http.MethodPost, "https://hub.mgt.home/api/cmd", nil)
	rBad.RemoteAddr = "127.0.0.1:50000"
	rBad.Header.Set("Origin", "https://evil.example")
	if st, _ := g.CheckSameOrigin(rBad); st != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", st)
	}

	rNoUI := httptest.NewRequest(http.MethodPost, "https://hub.mgt.home/api/cmd", nil)
	rNoUI.RemoteAddr = "100.108.84.113:50000"
	rNoUI.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "abc"})
	if st, _ := g.CheckSameOrigin(rNoUI); st != http.StatusForbidden {
		t.Fatalf("missing UI header status = %d, want 403", st)
	}

	rLoop := httptest.NewRequest(http.MethodPost, "/api/cmd", nil)
	rLoop.RemoteAddr = "127.0.0.1:50000"
	rLoop.Header.Set(UIHeader, "1")
	if got := g.ActorLabel(rLoop); got != "hub:web@localhost" {
		t.Fatalf("loopback UI actor = %q", got)
	}

	rTS := httptest.NewRequest(http.MethodPost, "/api/cmd", nil)
	rTS.RemoteAddr = "100.88.65.106:50000"
	rTS = g.WithResolvedPeer(rTS)
	if got := g.ActorLabel(rTS); got != "hub:ts:idea-s3" {
		t.Fatalf("trusted tailnet actor = %q", got)
	}
}
