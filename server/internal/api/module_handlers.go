package api

import (
	"fmt"
	"hub/server/internal/automation"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"io"
	"net/http"
	"strings"
	"time"
)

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
