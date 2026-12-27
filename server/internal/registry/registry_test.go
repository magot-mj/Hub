package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/store"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestFailFastIsolationAndPollFallback(t *testing.T) {
	var stateCalls atomic.Int32
	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			_ = json.NewEncoder(w).Encode(model.Manifest{
				ID:   "temp",
				Name: "Temp Sensor",
				Entities: []model.Entity{
					{ID: "c", Label: "Temp", Type: "number", Access: "ro"},
				},
			})
		case "/state":
			n := stateCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.State{Values: map[string]any{"c": float64(20 + n)}})
		case "/events":
			http.NotFound(w, r) // force polling fallback
		}
	}))
	defer goodSrv.Close()

	hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer hangSrv.Close()

	st, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	_ = st.SaveModule(model.ModuleConfig{ID: "temp", Class: "device", Endpoint: goodSrv.URL, Enabled: true, PollSec: 1})
	_ = st.SaveModule(model.ModuleConfig{ID: "hang", Class: "device", Endpoint: hangSrv.URL, Enabled: true, PollSec: 1})

	mgr := NewManager(st, broker.New())
	mgr.SetTimeouts(150*time.Millisecond, 200*time.Millisecond)
	mgr.SetHistoryCap(2)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer mgr.Stop()

	waitUntil(t, 3*time.Second, func() bool {
		good, ok1 := mgr.GetModule("temp")
		bad, ok2 := mgr.GetModule("hang")
		return ok1 && ok2 && good.Online && !bad.Online && bad.LastError != "" && stateCalls.Load() >= 2
	})

	good, _ := mgr.GetModule("temp")
	if len(good.History["c"]) > 2 {
		t.Fatalf("sparkline ring buffer exceeded cap: len=%d", len(good.History["c"]))
	}
}

func TestSSEUpdatesUnixSocketBearerAndCommands(t *testing.T) {
	const wantToken = "esp-secret"
	ssePush := make(chan float64, 4)

	mux := http.NewServeMux()
	authWrap := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+wantToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /manifest", authWrap(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(model.Manifest{
			ID:   "rgb",
			Name: "Desk RGB",
			Entities: []model.Entity{
				{ID: "brightness", Label: "Brightness", Type: "number", Access: "rw"},
			},
		})
	}))
	mux.HandleFunc("GET /state", authWrap(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(model.State{Values: map[string]any{"brightness": 30}})
	}))
	mux.HandleFunc("GET /events", authWrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		flusher.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case v := <-ssePush:
				fmt.Fprintf(w, "event: state\ndata: {\"values\":{\"brightness\":%.0f}}\n\n", v)
				flusher.Flush()
			}
		}
	}))
	mux.HandleFunc("POST /command", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req model.CommandRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Entity == "bad" {
			_ = json.NewEncoder(w).Encode(model.CommandResult{Ok: false, Outcome: "rejected", Reason: "invalid"})
			return
		}
		_ = json.NewEncoder(w).Encode(model.CommandResult{
			Ok:      true,
			Outcome: "queued",
			State:   model.State{Values: map[string]any{"brightness": req.Value}},
		})
	}))

	sockPath := filepath.Join(t.TempDir(), "rgb.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	st, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	_ = st.SaveModule(model.ModuleConfig{
		ID:          "rgb",
		Class:       "device",
		Endpoint:    "unix://" + sockPath,
		BearerToken: wantToken,
		Enabled:     true,
		PollSec:     5,
	})

	br := broker.New()
	eventsCh, unsub := br.Subscribe(16)
	defer unsub()

	mgr := NewManager(st, br)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer mgr.Stop()

	waitUntil(t, 2*time.Second, func() bool {
		mod, ok := mgr.GetModule("rgb")
		return ok && mod.Online && mod.State.Values["brightness"] == float64(30)
	})

	ssePush <- 85
	waitUntil(t, 2*time.Second, func() bool {
		mod, _ := mgr.GetModule("rgb")
		return mod.State.Values["brightness"] == float64(85)
	})

	select {
	case <-eventsCh:
	case <-time.After(time.Second):
		t.Fatalf("expected broker event on SSE state update")
	}

	res, err := mgr.Command(ctx, "rgb", model.CommandRequest{Entity: "brightness", Value: 50, Actor: "hub:cli"})
	if err != nil || !res.Ok || res.Outcome != "queued" {
		t.Fatalf("Command queued result = %+v err=%v", res, err)
	}
	badRes, err := mgr.Command(ctx, "rgb", model.CommandRequest{Entity: "bad"})
	if err != nil || badRes.Ok || badRes.Outcome != "rejected" {
		t.Fatalf("Command rejected result = %+v err=%v", badRes, err)
	}

	_ = srv.Close()
	offRes, _ := mgr.Command(ctx, "rgb", model.CommandRequest{Entity: "brightness", Value: 10})
	if offRes.Ok || offRes.Outcome != "offline" {
		t.Fatalf("Command offline result = %+v", offRes)
	}
}
