package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"hub/server/cmd/sys-health/collectors"
	"hub/server/internal/model"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const version = "0.1.0"

type server struct {
	mu         sync.RWMutex
	cfgPath    string
	probesDir  string
	homeDir    string
	cfg        collectors.Config
	collectors []collectors.Collector
}

func newServer(cfgPath, probesDir, homeDir string) (*server, error) {
	cfg, err := collectors.LoadOrInitConfig(cfgPath, homeDir)
	if err != nil {
		return nil, err
	}
	if probesDir != "" {
		if err := os.MkdirAll(probesDir, 0o700); err != nil {
			return nil, fmt.Errorf("create probes dir: %w", err)
		}
	}
	return &server{
		cfgPath:    cfgPath,
		probesDir:  probesDir,
		homeDir:    homeDir,
		cfg:        cfg,
		collectors: collectors.BuildCollectors(cfg, probesDir),
	}, nil
}

func (s *server) reload() error {
	cfg, err := collectors.LoadOrInitConfig(s.cfgPath, s.homeDir)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.collectors = collectors.BuildCollectors(cfg, s.probesDir)
	s.mu.Unlock()
	return nil
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manifest", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		cfg := s.cfg
		list := s.collectors
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, collectors.ManifestFromCollectors(cfg, list))
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		list := s.collectors
		s.mu.RUnlock()
		vals := collectors.CollectAll(r.Context(), list)
		writeJSON(w, http.StatusOK, model.State{
			Values:      vals,
			UpdatedAtMs: time.Now().UnixMilli(),
		})
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	home, _ := os.UserHomeDir()
	defaultDir := filepath.Join(home, ".local", "share", "sys-health")

	listen := flag.String("listen", "127.0.0.1:8766", "HTTP listen address")
	cfgPath := flag.String("config", filepath.Join(defaultDir, "config.json"), "Path to sys-health config.json")
	probesDir := flag.String("probes-dir", filepath.Join(defaultDir, "probes.d"), "Drop-in probe descriptor directory")
	showVer := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVer {
		fmt.Printf("sys-health v%s\n", version)
		return
	}

	srv, err := newServer(*cfgPath, *probesDir, home)
	if err != nil {
		log.Fatalf("sys-health init: %v", err)
	}

	sighup := make(chan os.Signal, 1)
	signal.Notify(sighup, syscall.SIGHUP)
	go func() {
		for range sighup {
			if err := srv.reload(); err != nil {
				log.Printf("sys-health reload failed: %v", err)
			} else {
				log.Printf("sys-health reloaded config")
			}
		}
	}()

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	log.Printf("sys-health v%s listening on http://%s (config=%s, probes=%s)", version, *listen, *cfgPath, *probesDir)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(fmt.Errorf("serve: %w", err))
	}
}
