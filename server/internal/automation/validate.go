package automation

import (
	"errors"
	"fmt"
	"hub/server/internal/model"
	"strconv"
	"strings"
	"time"
)

const maxSceneDepth = 8

func Validate(auto *model.Automations) error {
	if auto == nil {
		return errors.New("automations cannot be nil")
	}

	sceneIds := make(map[string]bool, len(auto.Scenes))
	scenesById := make(map[string]model.Scene, len(auto.Scenes))
	for i, sc := range auto.Scenes {
		if !isValidId(sc.Id) {
			return fmt.Errorf("scenes[%d]: invalid id %q", i, sc.Id)
		}
		if sceneIds[sc.Id] {
			return fmt.Errorf("scenes[%d]: duplicate id %q", i, sc.Id)
		}
		if len(sc.Steps) == 0 {
			return fmt.Errorf("scene %q: at least one step is required", sc.Id)
		}
		sceneIds[sc.Id] = true
		scenesById[sc.Id] = sc
	}

	for _, sc := range auto.Scenes {
		for j, st := range sc.Steps {
			if err := validateStep(st, scenesById, fmt.Sprintf("scene %q step[%d]", sc.Id, j)); err != nil {
				return err
			}
		}
	}

	for _, sc := range auto.Scenes {
		visiting := map[string]bool{sc.Id: true}
		if err := validateSceneRefs(sc.Id, sc.Steps, scenesById, 1, visiting); err != nil {
			return err
		}
	}

	schedIds := make(map[string]bool, len(auto.Schedules))
	for i, sch := range auto.Schedules {
		if !isValidId(sch.Id) {
			return fmt.Errorf("schedules[%d]: invalid id %q", i, sch.Id)
		}
		if schedIds[sch.Id] {
			return fmt.Errorf("schedules[%d]: duplicate id %q", i, sch.Id)
		}
		if len(sch.Days) == 0 {
			return fmt.Errorf("schedule %q: at least one weekday (1..7) is required", sch.Id)
		}
		seenDays := make(map[int]bool, len(sch.Days))
		for _, d := range sch.Days {
			if d < 1 || d > 7 {
				return fmt.Errorf("schedule %q: invalid weekday %d (want 1..7)", sch.Id, d)
			}
			if seenDays[d] {
				return fmt.Errorf("schedule %q: duplicate weekday %d", sch.Id, d)
			}
			seenDays[d] = true
		}
		if _, ok := parseClockMinutes(sch.Time); !ok {
			return fmt.Errorf("schedule %q: invalid time %q (want HH:MM)", sch.Id, sch.Time)
		}
		if tz := strings.TrimSpace(sch.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return fmt.Errorf("schedule %q: invalid timezone %q", sch.Id, tz)
			}
		}
		hasScene := strings.TrimSpace(sch.SceneId) != ""
		hasTarget := strings.TrimSpace(sch.Target) != ""
		if hasScene == hasTarget {
			return fmt.Errorf("schedule %q: set exactly one of sceneId or target", sch.Id)
		}
		if hasScene && !sceneIds[sch.SceneId] {
			return fmt.Errorf("schedule %q: unknown sceneId %q", sch.Id, sch.SceneId)
		}
		if hasTarget {
			if _, _, ok := parseTarget(sch.Target); !ok {
				return fmt.Errorf("schedule %q: invalid target %q", sch.Id, sch.Target)
			}
		}
		schedIds[sch.Id] = true
	}

	ruleIds := make(map[string]bool, len(auto.Rules))
	for i, r := range auto.Rules {
		if !isValidId(r.Id) {
			return fmt.Errorf("rules[%d]: invalid id %q", i, r.Id)
		}
		if ruleIds[r.Id] {
			return fmt.Errorf("rules[%d]: duplicate id %q", i, r.Id)
		}
		if _, _, ok := parseTarget(r.WhenEntity); !ok {
			return fmt.Errorf("rule %q: invalid whenEntity %q", r.Id, r.WhenEntity)
		}
		if !isValidOp(r.WhenOp) {
			return fmt.Errorf("rule %q: invalid whenOp %q", r.Id, r.WhenOp)
		}
		if r.ForMs < 0 {
			return fmt.Errorf("rule %q: forMs cannot be negative", r.Id)
		}
		if r.CooldownMs < 0 {
			return fmt.Errorf("rule %q: cooldownMs cannot be negative", r.Id)
		}
		for j, g := range r.Guards {
			switch g.Type {
			case "entity":
				if _, _, ok := parseTarget(g.Entity); !ok {
					return fmt.Errorf("rule %q guard[%d]: invalid entity %q", r.Id, j, g.Entity)
				}
				if !isValidOp(g.Op) {
					return fmt.Errorf("rule %q guard[%d]: invalid op %q", r.Id, j, g.Op)
				}
			case "time":
				if _, ok := parseClockMinutes(g.After); !ok {
					return fmt.Errorf("rule %q guard[%d]: invalid after %q", r.Id, j, g.After)
				}
				if _, ok := parseClockMinutes(g.Before); !ok {
					return fmt.Errorf("rule %q guard[%d]: invalid before %q", r.Id, j, g.Before)
				}
			default:
				return fmt.Errorf("rule %q guard[%d]: unknown type %q", r.Id, j, g.Type)
			}
		}
		hasScene := strings.TrimSpace(r.ThenSceneId) != ""
		hasSteps := len(r.ThenSteps) > 0
		if hasScene == hasSteps {
			return fmt.Errorf("rule %q: set exactly one of thenSceneId or thenSteps", r.Id)
		}
		if hasScene && !sceneIds[r.ThenSceneId] {
			return fmt.Errorf("rule %q: unknown thenSceneId %q", r.Id, r.ThenSceneId)
		}
		for j, st := range r.ThenSteps {
			if err := validateStep(st, scenesById, fmt.Sprintf("rule %q thenSteps[%d]", r.Id, j)); err != nil {
				return err
			}
		}
		if len(r.ThenSteps) > 0 {
			if err := validateSceneRefs("rule:"+r.Id, r.ThenSteps, scenesById, 1, map[string]bool{}); err != nil {
				return err
			}
		}
		ruleIds[r.Id] = true
	}

	return nil
}

func validateStep(st model.SceneStep, scenesById map[string]model.Scene, label string) error {
	hasTarget := strings.TrimSpace(st.Target) != ""
	hasScene := strings.TrimSpace(st.SceneId) != ""
	if hasTarget == hasScene {
		return fmt.Errorf("%s: set exactly one of target or sceneId", label)
	}
	if hasScene {
		if _, ok := scenesById[st.SceneId]; !ok {
			return fmt.Errorf("%s: unknown sceneId %q", label, st.SceneId)
		}
		if st.Value != nil {
			return fmt.Errorf("%s: sceneId step cannot specify value", label)
		}
	} else {
		if _, _, ok := parseTarget(st.Target); !ok {
			return fmt.Errorf("%s: invalid target %q (want <module>.<entity>)", label, st.Target)
		}
	}
	if st.DelayMs < 0 {
		return fmt.Errorf("%s: delayMs cannot be negative", label)
	}
	return nil
}

func validateSceneRefs(owner string, steps []model.SceneStep, scenesById map[string]model.Scene, depth int, visiting map[string]bool) error {
	for _, st := range steps {
		sid := strings.TrimSpace(st.SceneId)
		if sid == "" {
			continue
		}
		if visiting[sid] {
			return fmt.Errorf("scene %q: cycle detected involving %q", owner, sid)
		}
		if depth > maxSceneDepth {
			return fmt.Errorf("scene %q: nesting depth exceeds maximum of %d", owner, maxSceneDepth)
		}
		sub, ok := scenesById[sid]
		if !ok {
			return fmt.Errorf("scene %q: unknown sceneId %q", owner, sid)
		}
		visiting[sid] = true
		if err := validateSceneRefs(owner, sub.Steps, scenesById, depth+1, visiting); err != nil {
			delete(visiting, sid)
			return err
		}
		delete(visiting, sid)
	}
	return nil
}

const (
	maxEntitySegments = 5
	maxEntityIdLen    = 128
)

func isValidId(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return false
		}
		if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isValidEntityId(s string) bool {
	if len(s) == 0 || len(s) > maxEntityIdLen {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > maxEntitySegments {
		return false
	}
	for _, seg := range parts {
		if !isValidId(seg) {
			return false
		}
	}
	return true
}

func parseTarget(target string) (string, string, bool) {
	mod, ent, ok := strings.Cut(strings.TrimSpace(target), ".")
	if !ok || !isValidId(mod) || !isValidEntityId(ent) {
		return "", "", false
	}
	return mod, ent, true
}

func parseClockMinutes(hhmm string) (int, bool) {
	if len(hhmm) != 5 || hhmm[2] != ':' {
		return 0, false
	}
	hh, err1 := strconv.Atoi(hhmm[:2])
	mm, err2 := strconv.Atoi(hhmm[3:])
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

func isValidOp(op string) bool {
	switch op {
	case "eq", "neq", "gt", "gte", "lt", "lte":
		return true
	default:
		return false
	}
}
