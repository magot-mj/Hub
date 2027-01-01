package api

import (
	"errors"
	"fmt"
	"hub/server/internal/automation"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"net/http"
	"strconv"
	"strings"
)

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
	if errors.Is(err, automation.ErrSceneIsTemplate) {
		writeError(w, http.StatusBadRequest, err.Error())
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
