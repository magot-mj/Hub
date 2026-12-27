package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	UIHeader                 = "X-Hub-UI"
	ActorHeader              = "X-Hub-Actor"
	SessionCookieName        = "hub_session"
	DefaultTailscaleSockPath = "/run/tailscale/tailscaled.sock"
	SessionTTL               = 30 * 24 * time.Hour
	MaxLoginFailures         = 5
	LoginLockoutWindow       = 60 * time.Second
	MinPasswordLength        = 8
	pbkdf2Algorithm          = "pbkdf2-sha256"
	pbkdf2Iterations         = 600_000
	pbkdf2SaltBytes          = 16
	pbkdf2KeyBytes           = 32
	maxActorLength           = 64
	whoisTimeout             = 500 * time.Millisecond
)

var (
	tailnetV4 = netip.MustParsePrefix("100.64.0.0/10")
	tailnetV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

type PeerResolver func(remoteAddr string) string
type peerContextKey struct{}
type proxiedAppContextKey struct{}

func WithProxiedApp(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}
	return r.WithContext(context.WithValue(r.Context(), proxiedAppContextKey{}, true))
}

func isProxiedApp(r *http.Request) bool {
	if r == nil {
		return false
	}
	ok, _ := r.Context().Value(proxiedAppContextKey{}).(bool)
	return ok
}

type Guard interface {
	WithResolvedPeer(r *http.Request) *http.Request
	CheckPeer(r *http.Request) (int, error)
	CheckAdmin(r *http.Request) (int, error)
	CheckSameOrigin(r *http.Request) (int, error)
	SessionInfo(r *http.Request) (authenticated bool, tier string)
	PasswordConfigured() bool
	LoginWithPassword(r *http.Request, password string) (token string, status int, err error)
	Logout(r *http.Request)
	ActorLabel(r *http.Request) string
}

type DefaultGuard struct {
	adminToken   string
	trustedNodes map[string]bool
	resolvePeer  PeerResolver

	mu           sync.Mutex
	passwordHash string
	sessions     map[string]time.Time
	failures     map[string][]time.Time
	nowFn        func() time.Time
}

func NewGuard(adminToken string, trustedNodes []string, resolvePeer PeerResolver) *DefaultGuard {
	trusted := make(map[string]bool, len(trustedNodes))
	for _, n := range trustedNodes {
		clean := strings.ToLower(strings.TrimSpace(n))
		if clean != "" {
			trusted[clean] = true
		}
	}
	return &DefaultGuard{
		adminToken:   adminToken,
		trustedNodes: trusted,
		resolvePeer:  resolvePeer,
		sessions:     map[string]time.Time{},
		failures:     map[string][]time.Time{},
		nowFn:        time.Now,
	}
}

func (g *DefaultGuard) SetPasswordHash(hash string) {
	g.mu.Lock()
	g.passwordHash = strings.TrimSpace(hash)
	g.mu.Unlock()
}

func (g *DefaultGuard) SetClock(fn func() time.Time) {
	g.mu.Lock()
	if fn == nil {
		g.nowFn = time.Now
	} else {
		g.nowFn = fn
	}
	g.mu.Unlock()
}

func (g *DefaultGuard) PasswordConfigured() bool {
	g.mu.Lock()
	ok := g.passwordHash != ""
	g.mu.Unlock()
	return ok
}

func (g *DefaultGuard) nowLocked() time.Time {
	if g.nowFn == nil {
		return time.Now()
	}
	return g.nowFn()
}

func parseRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func IsLoopback(remoteAddr string) bool {
	addr, ok := parseRemoteIP(remoteAddr)
	return ok && addr.IsLoopback()
}

func IsTailnet(remoteAddr string) bool {
	addr, ok := parseRemoteIP(remoteAddr)
	if !ok {
		return false
	}
	return tailnetV4.Contains(addr) || tailnetV6.Contains(addr)
}

func (g *DefaultGuard) CheckPeer(r *http.Request) (int, error) {
	if IsLoopback(r.RemoteAddr) || IsTailnet(r.RemoteAddr) {
		return 0, nil
	}
	return http.StatusForbidden, errors.New("access requires loopback or tailnet")
}

func (g *DefaultGuard) WithResolvedPeer(r *http.Request) *http.Request {
	if r == nil || !IsTailnet(r.RemoteAddr) || g.resolvePeer == nil {
		return r
	}
	if _, cached := r.Context().Value(peerContextKey{}).(string); cached {
		return r
	}
	peer := sanitizeActor(g.resolvePeer(r.RemoteAddr))
	return r.WithContext(context.WithValue(r.Context(), peerContextKey{}, peer))
}

func (g *DefaultGuard) resolvedPeer(r *http.Request) string {
	if r != nil {
		if cached, ok := r.Context().Value(peerContextKey{}).(string); ok {
			return cached
		}
	}
	if g.resolvePeer == nil {
		return ""
	}
	return sanitizeActor(g.resolvePeer(r.RemoteAddr))
}

func (g *DefaultGuard) isTrustedPeer(r *http.Request) bool {
	if len(g.trustedNodes) == 0 {
		return false
	}
	peer := strings.ToLower(g.resolvedPeer(r))
	return peer != "" && g.trustedNodes[peer]
}

func (g *DefaultGuard) hasValidBearer(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && g.adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(g.adminToken)) == 1
}

func (g *DefaultGuard) hasValidSession(r *http.Request) bool {
	var tokens []string
	for _, c := range r.Cookies() {
		if c.Name == SessionCookieName && c.Value != "" {
			tokens = append(tokens, c.Value)
		}
	}
	if len(tokens) == 0 {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowLocked()
	for _, tok := range tokens {
		exp, ok := g.sessions[tok]
		if !ok {
			continue
		}
		if !now.Before(exp) {
			delete(g.sessions, tok)
			continue
		}
		g.sessions[tok] = now.Add(SessionTTL)
		return true
	}
	return false
}

func (g *DefaultGuard) SessionInfo(r *http.Request) (bool, string) {
	if IsLoopback(r.RemoteAddr) {
		return true, "loopback"
	}
	if !IsTailnet(r.RemoteAddr) {
		return false, "none"
	}
	if g.isTrustedPeer(r) {
		return true, "trusted"
	}
	if g.hasValidBearer(r) {
		return true, "bearer"
	}
	if g.hasValidSession(r) {
		return true, "session"
	}
	return false, "none"
}

func (g *DefaultGuard) CheckAdmin(r *http.Request) (int, error) {
	if IsLoopback(r.RemoteAddr) {
		return 0, nil
	}
	if !IsTailnet(r.RemoteAddr) {
		return http.StatusForbidden, errors.New("admin access requires loopback or tailnet")
	}
	if g.isTrustedPeer(r) || g.hasValidBearer(r) || g.hasValidSession(r) {
		return 0, nil
	}
	return http.StatusUnauthorized, errors.New("authentication required")
}

func (g *DefaultGuard) CheckSameOrigin(r *http.Request) (int, error) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return 0, nil
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return http.StatusForbidden, errors.New("cross-site request rejected")
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return http.StatusForbidden, errors.New("cross-origin request rejected")
		}
	}
	if !IsLoopback(r.RemoteAddr) && !g.isTrustedPeer(r) && !g.hasValidBearer(r) && !strings.HasPrefix(r.URL.Path, "/api/apps/") && !isProxiedApp(r) {
		if _, err := r.Cookie(SessionCookieName); err == nil {
			if r.Header.Get(UIHeader) != "1" {
				return http.StatusForbidden, errors.New("missing UI request header")
			}
		}
	}
	return 0, nil
}

func (g *DefaultGuard) LoginWithPassword(r *http.Request, password string) (string, int, error) {
	if status, err := g.CheckPeer(r); status != 0 {
		return "", status, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.passwordHash == "" {
		return "", http.StatusServiceUnavailable, errors.New("admin password not configured")
	}

	ipKey := r.RemoteAddr
	if addr, ok := parseRemoteIP(r.RemoteAddr); ok {
		ipKey = addr.String()
	}

	now := g.nowLocked()
	cutoff := now.Add(-LoginLockoutWindow)
	recent := g.failures[ipKey][:0]
	for _, ts := range g.failures[ipKey] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) == 0 {
		delete(g.failures, ipKey)
	} else {
		g.failures[ipKey] = recent
	}
	if len(recent) >= MaxLoginFailures {
		return "", http.StatusTooManyRequests, errors.New("too many failed attempts; try again later")
	}

	if !VerifyPassword(password, g.passwordHash) {
		g.failures[ipKey] = append(g.failures[ipKey], now)
		return "", http.StatusUnauthorized, errors.New("invalid password")
	}
	delete(g.failures, ipKey)

	token, err := generateSessionToken()
	if err != nil {
		return "", http.StatusInternalServerError, err
	}
	g.sessions[token] = now.Add(SessionTTL)
	return token, 0, nil
}

func (g *DefaultGuard) Logout(r *http.Request) {
	var tokens []string
	for _, c := range r.Cookies() {
		if c.Name == SessionCookieName && c.Value != "" {
			tokens = append(tokens, c.Value)
		}
	}
	if len(tokens) == 0 {
		return
	}
	g.mu.Lock()
	for _, tok := range tokens {
		delete(g.sessions, tok)
	}
	g.mu.Unlock()
}

func (g *DefaultGuard) ActorLabel(r *http.Request) string {
	if IsLoopback(r.RemoteAddr) {
		if actor := sanitizeActor(r.Header.Get(ActorHeader)); actor != "" {
			return "hub:cli:" + actor
		}
		if r.Header.Get(UIHeader) == "1" {
			return "hub:web@localhost"
		}
		return "hub:cli@localhost"
	}
	if IsTailnet(r.RemoteAddr) {
		if peer := g.resolvedPeer(r); peer != "" {
			return "hub:ts:" + peer
		}
		if addr, ok := parseRemoteIP(r.RemoteAddr); ok {
			return "hub:web:" + addr.String()
		}
		return "hub:web:unknown"
	}
	return "hub:unknown"
}

func NewSessionCookie(token string, secure bool, maxAge int) *http.Cookie {
	return NewSessionCookieWithDomain(token, "", secure, maxAge)
}

func NewSessionCookieWithDomain(token, domain string, secure bool, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Domain:   domain,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	}
}

func sanitizeActor(raw string) string {
	var b strings.Builder
	for _, ch := range strings.TrimSpace(raw) {
		if ch < 0x20 || ch == 0x7f {
			continue
		}
		if b.Len() >= maxActorLength {
			break
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLength {
		return "", fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	}
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyBytes)
	if err != nil {
		return "", fmt.Errorf("derive key: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", pbkdf2Algorithm, pbkdf2Iterations, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func VerifyPassword(password, encodedHash string) bool {
	if password == "" || encodedHash == "" {
		return false
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 4 || parts[0] != pbkdf2Algorithm {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 1 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	wantKey, err := hex.DecodeString(parts[3])
	if err != nil || len(wantKey) == 0 {
		return false
	}
	gotKey, err := pbkdf2.Key(sha256.New, password, salt, iters, len(wantKey))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(gotKey, wantKey) == 1
}

func generateSessionToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("failed to generate session token")
	}
	return hex.EncodeToString(b[:]), nil
}

type whoisResponse struct {
	Node struct {
		ComputedName string `json:"ComputedName"`
		Name         string `json:"Name"`
	} `json:"Node"`
}

func NewTailscaleWhoisResolver(socketPath string) PeerResolver {
	if socketPath == "" {
		socketPath = DefaultTailscaleSockPath
	}
	client := &http.Client{
		Timeout: whoisTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
	}
	return func(remoteAddr string) string {
		addr, ok := parseRemoteIP(remoteAddr)
		if !ok {
			return ""
		}
		req, err := http.NewRequest(http.MethodGet, "http://local-tailscaled.sock/localapi/v0/whois?addr="+url.QueryEscape(addr.String()), nil)
		if err != nil {
			return ""
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				_ = resp.Body.Close()
			}
			return ""
		}
		defer resp.Body.Close()
		var wr whoisResponse
		if err := json.NewDecoder(resp.Body).Decode(&wr); err != nil {
			return ""
		}
		name := wr.Node.ComputedName
		if name == "" {
			name, _, _ = strings.Cut(wr.Node.Name, ".")
		}
		return sanitizeActor(name)
	}
}
