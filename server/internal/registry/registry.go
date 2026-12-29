package registry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/store"
	"io"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	DefaultDialTimeout     = 1500 * time.Millisecond
	DefaultRequestTimeout  = 3 * time.Second
	DefaultHistoryCap      = 120
	DefaultManifestRefresh = 60 * time.Second
)

var errSSENotSupported = errors.New("sse not supported")

type Sample struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

type ModuleSnapshot struct {
	Config     model.ModuleConfig  `json:"config"`
	Manifest   *model.Manifest     `json:"manifest,omitempty"`
	State      model.State         `json:"state"`
	History    map[string][]Sample `json:"history,omitempty"`
	Online     bool                `json:"online"`
	LastSeenMs int64               `json:"lastSeenMs"`
	LastError  string              `json:"lastError,omitempty"`
}

type RegistrySnapshot struct {
	Modules    []ModuleSnapshot        `json:"modules"`
	LoadErrors []model.ModuleLoadError `json:"loadErrors,omitempty"`
}

type StateChangeHandler func(moduleId string, prev, curr model.State)

type Registry interface {
	Start(ctx context.Context) error
	Reload() error
	Stop()
	Snapshot() RegistrySnapshot
	GetModule(id string) (ModuleSnapshot, bool)
	Probe(ctx context.Context, endpoint, bearerToken string) (*model.Manifest, error)
	Command(ctx context.Context, moduleId string, req model.CommandRequest) (model.CommandResult, error)
	SetStateChangeHandler(fn StateChangeHandler)
}

type moduleRuntime struct {
	cfg          model.ModuleConfig
	manifest     *model.Manifest
	manifestAtMs int64
	state        model.State
	history      map[string][]Sample
	online       bool
	lastSeenMs   int64
	lastError    string
}

type Manager struct {
	store           store.Store
	broker          broker.Broker
	dialTimeout     time.Duration
	requestTimeout  time.Duration
	historyCap      int
	manifestRefresh time.Duration
	nowFn           func() int64

	mu       sync.RWMutex
	modules  map[string]*moduleRuntime
	loadErrs []model.ModuleLoadError
	onChange StateChangeHandler

	lifeMu    sync.Mutex
	rootCtx   context.Context
	runCancel context.CancelFunc
	workersWG sync.WaitGroup
}

func NewManager(st store.Store, br broker.Broker) *Manager {
	return &Manager{
		store:           st,
		broker:          br,
		dialTimeout:     DefaultDialTimeout,
		requestTimeout:  DefaultRequestTimeout,
		historyCap:      DefaultHistoryCap,
		manifestRefresh: DefaultManifestRefresh,
		nowFn:           func() int64 { return time.Now().UnixMilli() },
		modules:         make(map[string]*moduleRuntime),
	}
}

func (m *Manager) SetTimeouts(dial, req time.Duration) {
	if dial > 0 {
		m.dialTimeout = dial
	}
	if req > 0 {
		m.requestTimeout = req
	}
}

func (m *Manager) SetHistoryCap(cap int) {
	if cap > 0 {
		m.historyCap = cap
	}
}

func (m *Manager) SetManifestRefresh(d time.Duration) {
	if d > 0 {
		m.manifestRefresh = d
	}
}

func (m *Manager) SetStateChangeHandler(fn StateChangeHandler) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *Manager) Start(ctx context.Context) error {
	m.lifeMu.Lock()
	m.rootCtx = ctx
	m.lifeMu.Unlock()
	return m.Reload()
}

func (m *Manager) Stop() {
	m.lifeMu.Lock()
	if m.runCancel != nil {
		m.runCancel()
		m.runCancel = nil
	}
	m.lifeMu.Unlock()
	m.workersWG.Wait()
}

func (m *Manager) Reload() error {
	mods, loadErrs, err := m.store.LoadModules()
	if err != nil {
		return err
	}

	m.lifeMu.Lock()
	if m.runCancel != nil {
		m.runCancel()
		m.runCancel = nil
	}
	rootCtx := m.rootCtx
	if rootCtx == nil {
		rootCtx = context.Background()
	}
	m.lifeMu.Unlock()
	m.workersWG.Wait()

	next := make(map[string]*moduleRuntime, len(mods))
	for _, cfg := range mods {
		next[cfg.Id] = &moduleRuntime{
			cfg:     cfg,
			state:   model.State{Values: map[string]any{}},
			history: map[string][]Sample{},
		}
	}

	m.mu.Lock()
	m.modules = next
	m.loadErrs = append([]model.ModuleLoadError(nil), loadErrs...)
	m.mu.Unlock()

	runCtx, cancel := context.WithCancel(rootCtx)
	m.lifeMu.Lock()
	m.runCancel = cancel
	m.lifeMu.Unlock()

	for _, cfg := range mods {
		if !cfg.Enabled {
			continue
		}
		m.workersWG.Add(1)
		go func(c model.ModuleConfig) {
			defer m.workersWG.Done()
			m.runWorker(runCtx, c)
		}(cfg)
	}
	return nil
}

func (m *Manager) Snapshot() RegistrySnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ids := make([]string, 0, len(m.modules))
	for id := range m.modules {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]ModuleSnapshot, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneRuntime(m.modules[id]))
	}
	errs := append([]model.ModuleLoadError(nil), m.loadErrs...)
	return RegistrySnapshot{
		Modules:    out,
		LoadErrors: errs,
	}
}

func (m *Manager) GetModule(id string) (ModuleSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt, ok := m.modules[id]
	if !ok {
		return ModuleSnapshot{}, false
	}
	return cloneRuntime(rt), true
}

func (m *Manager) Probe(ctx context.Context, endpoint, bearerToken string) (*model.Manifest, error) {
	client, baseURL, err := m.newHTTPClient(endpoint, m.requestTimeout)
	if err != nil {
		return nil, err
	}
	var manifest model.Manifest
	if err := doGetJSON(ctx, client, baseURL+"/manifest", bearerToken, &manifest); err != nil {
		return nil, err
	}
	if strings.TrimSpace(manifest.Id) == "" {
		return nil, errors.New("manifest missing id")
	}
	return &manifest, nil
}

func (m *Manager) Command(ctx context.Context, moduleId string, req model.CommandRequest) (model.CommandResult, error) {
	m.mu.RLock()
	rt, ok := m.modules[moduleId]
	if !ok {
		m.mu.RUnlock()
		return model.CommandResult{Ok: false, Outcome: "rejected", Reason: "module not found"}, errors.New("module not found")
	}
	cfg := rt.cfg
	curState := cloneState(rt.state)
	m.mu.RUnlock()

	endpoint := classAEndpoint(cfg)
	if !cfg.Enabled || endpoint == "" {
		return model.CommandResult{Ok: false, Outcome: "rejected", Reason: "module does not accept commands", State: curState}, nil
	}

	client, baseURL, err := m.newHTTPClient(endpoint, m.requestTimeout)
	if err != nil {
		return model.CommandResult{Ok: false, Outcome: "offline", Reason: err.Error(), State: curState}, err
	}

	body, err := json.Marshal(req)
	if err != nil {
		return model.CommandResult{Ok: false, Outcome: "rejected", Reason: err.Error(), State: curState}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/command", bytes.NewReader(body))
	if err != nil {
		return model.CommandResult{Ok: false, Outcome: "offline", Reason: err.Error(), State: curState}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if cfg.BearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+cfg.BearerToken)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		m.markOffline(cfg.Id, err.Error())
		return model.CommandResult{Ok: false, Outcome: "offline", Reason: err.Error(), State: curState}, nil
	}
	defer resp.Body.Close()

	var res model.CommandResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&res); err != nil {
		return model.CommandResult{Ok: false, Outcome: "rejected", Reason: "invalid module response", State: curState}, err
	}
	if res.State.Values != nil {
		m.applyState(cfg.Id, res.State)
	}
	return res, nil
}

func (m *Manager) runWorker(ctx context.Context, cfg model.ModuleConfig) {
	pollInterval := time.Duration(cfg.PollSec) * time.Second
	if pollInterval <= 0 {
		pollInterval = 10 * time.Second
	}

	endpoint := classAEndpoint(cfg)
	if endpoint == "" {
		m.runAppReachabilityLoop(ctx, cfg, pollInterval)
		return
	}

	sseSupported := true
	for {
		if ctx.Err() != nil {
			return
		}

		client, baseURL, err := m.newHTTPClient(endpoint, m.requestTimeout)
		if err != nil {
			m.markOffline(cfg.Id, err.Error())
			if !sleepCtx(ctx, pollInterval) {
				return
			}
			continue
		}

		if err := m.syncManifestAndState(ctx, client, baseURL, cfg); err != nil {
			m.markOffline(cfg.Id, err.Error())
			if !sleepCtx(ctx, pollInterval) {
				return
			}
			continue
		}

		if sseSupported {
			err := m.streamEvents(ctx, endpoint, cfg)
			if errors.Is(err, errSSENotSupported) {
				sseSupported = false
			} else if err != nil && ctx.Err() == nil {
				m.markOffline(cfg.Id, err.Error())
			}
		}

		if !sseSupported {
			if !sleepCtx(ctx, pollInterval) {
				return
			}
			continue
		}
		if !sleepCtx(ctx, minDuration(pollInterval, 2*time.Second)) {
			return
		}
	}
}

func (m *Manager) runAppReachabilityLoop(ctx context.Context, cfg model.ModuleConfig, interval time.Duration) {
	for {
		if ctx.Err() != nil {
			return
		}
		client, baseURL, err := m.newHTTPClient(cfg.Endpoint, m.requestTimeout)
		if err != nil {
			m.markOffline(cfg.Id, err.Error())
		} else {
			req, _ := http.NewRequestWithContext(ctx, http.MethodHead, baseURL+"/", nil)
			if cfg.BearerToken != "" {
				req.Header.Set("Authorization", "Bearer "+cfg.BearerToken)
			}
			resp, err := client.Do(req)
			if err != nil {
				m.markOffline(cfg.Id, err.Error())
			} else {
				_ = resp.Body.Close()
				m.markOnline(cfg.Id)
			}
		}
		if !sleepCtx(ctx, interval) {
			return
		}
	}
}

func (m *Manager) syncManifestAndState(ctx context.Context, client *http.Client, baseURL string, cfg model.ModuleConfig) error {
	now := m.nowFn()
	m.mu.RLock()
	rt := m.modules[cfg.Id]
	needsManifest := rt != nil && (rt.manifest == nil || now-rt.manifestAtMs >= m.manifestRefresh.Milliseconds())
	m.mu.RUnlock()

	if needsManifest {
		var manifest model.Manifest
		if err := doGetJSON(ctx, client, baseURL+"/manifest", cfg.BearerToken, &manifest); err != nil {
			return fmt.Errorf("manifest: %w", err)
		}
		var changedSnap *ModuleSnapshot
		m.mu.Lock()
		if cur := m.modules[cfg.Id]; cur != nil {
			wasOnline := cur.online
			changed := cur.manifest != nil && !reflect.DeepEqual(*cur.manifest, manifest)
			cp := manifest
			cur.manifest = &cp
			cur.manifestAtMs = m.nowFn()
			if wasOnline && changed {
				snap := cloneRuntime(cur)
				changedSnap = &snap
			}
		}
		m.mu.Unlock()
		if changedSnap != nil && m.broker != nil {
			m.broker.Publish(broker.Event{Type: "module_status", Data: *changedSnap})
		}
	}

	var st model.State
	if err := doGetJSON(ctx, client, baseURL+"/state", cfg.BearerToken, &st); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	m.applyState(cfg.Id, st)
	return nil
}

func (m *Manager) streamEvents(ctx context.Context, endpoint string, cfg model.ModuleConfig) error {
	client, baseURL, err := m.newHTTPClient(endpoint, 0)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.BearerToken)
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return errSSENotSupported
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events HTTP %d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var eventName string
	var dataLines []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(dataLines) > 0 && (eventName == "" || eventName == "state") {
				var st model.State
				if err := json.Unmarshal([]byte(strings.Join(dataLines, "\n")), &st); err == nil && st.Values != nil {
					m.applyState(cfg.Id, st)
				}
			}
			eventName = ""
			dataLines = dataLines[:0]
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(v))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.EOF
}

func (m *Manager) applyState(id string, st model.State) {
	now := m.nowFn()
	if st.UpdatedAtMs == 0 {
		st.UpdatedAtMs = now
	}
	if st.Values == nil {
		st.Values = map[string]any{}
	}

	var prev model.State
	var statusChanged bool
	var onChange StateChangeHandler
	var snap ModuleSnapshot

	m.mu.Lock()
	rt := m.modules[id]
	if rt == nil {
		m.mu.Unlock()
		return
	}
	prev = cloneState(rt.state)
	statusChanged = !rt.online || rt.lastError != ""
	rt.state = cloneState(st)
	rt.online = true
	rt.lastSeenMs = now
	rt.lastError = ""
	for k, v := range st.Values {
		if num, ok := toFloat64(v); ok {
			h := append(rt.history[k], Sample{T: st.UpdatedAtMs, V: num})
			if len(h) > m.historyCap {
				h = h[len(h)-m.historyCap:]
			}
			rt.history[k] = h
		}
	}
	onChange = m.onChange
	snap = cloneRuntime(rt)
	m.mu.Unlock()

	if m.broker != nil {
		if statusChanged {
			m.broker.Publish(broker.Event{Type: "module_status", Data: snap})
		}
		m.broker.Publish(broker.Event{Type: "state", Data: map[string]any{
			"moduleId": id,
			"state":    snap.State,
			"history":  snap.History,
		}})
	}
	if onChange != nil {
		onChange(id, prev, snap.State)
	}
}

func (m *Manager) markOnline(id string) {
	now := m.nowFn()
	var changed bool
	var snap ModuleSnapshot

	m.mu.Lock()
	if rt := m.modules[id]; rt != nil {
		changed = !rt.online || rt.lastError != ""
		rt.online = true
		rt.lastSeenMs = now
		rt.lastError = ""
		snap = cloneRuntime(rt)
	}
	m.mu.Unlock()

	if changed && m.broker != nil {
		m.broker.Publish(broker.Event{Type: "module_status", Data: snap})
	}
}

func (m *Manager) markOffline(id, reason string) {
	var changed bool
	var snap ModuleSnapshot

	m.mu.Lock()
	if rt := m.modules[id]; rt != nil {
		changed = rt.online || rt.lastError != reason
		rt.online = false
		rt.lastError = reason
		snap = cloneRuntime(rt)
	}
	m.mu.Unlock()

	if changed && m.broker != nil {
		m.broker.Publish(broker.Event{Type: "module_status", Data: snap})
	}
}

func (m *Manager) newHTTPClient(endpoint string, timeout time.Duration) (*http.Client, string, error) {
	ep := strings.TrimSpace(endpoint)
	dialer := &net.Dialer{Timeout: m.dialTimeout}
	tr := &http.Transport{
		ResponseHeaderTimeout: m.requestTimeout,
	}

	var baseURL string
	if sock, ok := strings.CutPrefix(ep, "unix://"); ok {
		if sock == "" {
			return nil, "", errors.New("empty unix socket path")
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", sock)
		}
		baseURL = "http://unix"
	} else if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		tr.DialContext = dialer.DialContext
		baseURL = strings.TrimRight(ep, "/")
	} else {
		return nil, "", fmt.Errorf("unsupported endpoint %q", ep)
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}, baseURL, nil
}

func doGetJSON(ctx context.Context, client *http.Client, url, bearer string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst)
}

func classAEndpoint(cfg model.ModuleConfig) string {
	if cfg.Class == "app" {
		return strings.TrimSpace(cfg.ClassAEndpoint)
	}
	return strings.TrimSpace(cfg.Endpoint)
}

func cloneState(st model.State) model.State {
	vals := make(map[string]any, len(st.Values))
	for k, v := range st.Values {
		vals[k] = v
	}
	return model.State{
		Values:      vals,
		UpdatedAtMs: st.UpdatedAtMs,
	}
}

func cloneRuntime(rt *moduleRuntime) ModuleSnapshot {
	var mf *model.Manifest
	if rt.manifest != nil {
		cp := *rt.manifest
		if rt.manifest.Entities != nil {
			cp.Entities = make([]model.Entity, len(rt.manifest.Entities))
			for i, e := range rt.manifest.Entities {
				if e.Options != nil {
					e.Options = append([]model.EnumOption(nil), e.Options...)
				}
				if e.PathLabels != nil {
					e.PathLabels = append([]string(nil), e.PathLabels...)
				}
				cp.Entities[i] = e
			}
		}
		mf = &cp
	}
	hist := make(map[string][]Sample, len(rt.history))
	for k, list := range rt.history {
		hist[k] = append([]Sample(nil), list...)
	}
	return ModuleSnapshot{
		Config:     rt.cfg,
		Manifest:   mf,
		State:      cloneState(rt.state),
		History:    hist,
		Online:     rt.online,
		LastSeenMs: rt.lastSeenMs,
		LastError:  rt.lastError,
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
