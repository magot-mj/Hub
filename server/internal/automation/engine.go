package automation

import (
	"context"
	"fmt"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/registry"
	"hub/server/internal/store"
	"sort"
	"strings"
	"sync"
	"time"
)

type sceneRun struct {
	runSeq uint64
	scene  model.Scene
	info   RunInfo
	timer  Timer
	done   bool
}

type ruleState struct {
	wasMatch  bool
	holdTimer Timer
	holdSeq   uint64
	lastFired time.Time
}

type Manager struct {
	store      store.Store
	reg        registry.Registry
	broker     broker.Broker
	clock      Clock
	defaultLoc *time.Location

	mu           sync.Mutex
	rootCtx      context.Context
	started      bool
	auto         *model.Automations
	runs         map[string]*sceneRun
	runSeq       uint64
	schedTimer   Timer
	lastFiredMin map[string]string
	ruleStates   map[string]*ruleState
}

func NewManager(st store.Store, reg registry.Registry, br broker.Broker, defaultTZ string, clk Clock) *Manager {
	if clk == nil {
		clk = RealClock{}
	}
	loc, err := time.LoadLocation(strings.TrimSpace(defaultTZ))
	if err != nil || loc == nil {
		loc = time.UTC
	}
	return &Manager{
		store:      st,
		reg:        reg,
		broker:     br,
		clock:      clk,
		defaultLoc: loc,
		auto: &model.Automations{
			Scenes:    []model.Scene{},
			Schedules: []model.Schedule{},
			Rules:     []model.Rule{},
		},
		runs:         map[string]*sceneRun{},
		lastFiredMin: map[string]string{},
		ruleStates:   map[string]*ruleState{},
	}
}

func (m *Manager) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := m.Reload(); err != nil {
		return err
	}
	m.mu.Lock()
	m.rootCtx = ctx
	m.started = true
	if m.schedTimer != nil {
		m.schedTimer.Stop()
	}
	m.scheduleNextTickLocked()
	m.mu.Unlock()
	return nil
}

func (m *Manager) Reload() error {
	auto, err := m.store.LoadAutomations()
	if err != nil {
		return err
	}
	if err := Validate(auto); err != nil {
		return err
	}
	enabledRules := make(map[string]bool, len(auto.Rules))
	for _, r := range auto.Rules {
		if r.Enabled {
			enabledRules[r.Id] = true
		}
	}

	m.mu.Lock()
	m.auto = auto
	for id, rs := range m.ruleStates {
		if !enabledRules[id] {
			if rs.holdTimer != nil {
				rs.holdTimer.Stop()
				rs.holdTimer = nil
				rs.holdSeq++
			}
			delete(m.ruleStates, id)
		}
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	m.started = false
	if m.schedTimer != nil {
		m.schedTimer.Stop()
		m.schedTimer = nil
	}
	for id, run := range m.runs {
		if run.timer != nil {
			run.timer.Stop()
		}
		run.done = true
		delete(m.runs, id)
	}
	for _, rs := range m.ruleStates {
		if rs.holdTimer != nil {
			rs.holdTimer.Stop()
			rs.holdTimer = nil
			rs.holdSeq++
		}
	}
	m.mu.Unlock()
}

func flattenSceneSteps(scenesById map[string]model.Scene, steps []model.SceneStep, depth int, visiting map[string]bool) []model.SceneStep {
	out := make([]model.SceneStep, 0, len(steps))
	for _, st := range steps {
		sid := strings.TrimSpace(st.SceneId)
		if sid == "" {
			out = append(out, st)
			continue
		}
		sub, ok := scenesById[sid]
		if !ok || depth > maxSceneDepth || visiting[sid] {
			continue
		}
		visiting[sid] = true
		subSteps := flattenSceneSteps(scenesById, sub.Steps, depth+1, visiting)
		delete(visiting, sid)
		if len(subSteps) > 0 {
			subSteps[0].DelayMs += st.DelayMs
			out = append(out, subSteps...)
		}
	}
	return out
}

func (m *Manager) scenesByIdLocked() map[string]model.Scene {
	out := make(map[string]model.Scene, len(m.auto.Scenes))
	for _, sc := range m.auto.Scenes {
		cp := sc
		cp.Steps = append([]model.SceneStep(nil), sc.Steps...)
		out[sc.Id] = cp
	}
	return out
}

func (m *Manager) RunScene(ctx context.Context, sceneId, actor string) (RunInfo, error) {
	return m.runSceneById(ctx, sceneId, actor, false)
}

func (m *Manager) runSceneById(ctx context.Context, sceneId, actor string, allowTemplate bool) (RunInfo, error) {
	m.mu.Lock()
	scenesById := m.scenesByIdLocked()
	found, ok := scenesById[sceneId]
	m.mu.Unlock()
	if !ok {
		return RunInfo{}, ErrSceneNotFound
	}
	if found.Template && !allowTemplate {
		return RunInfo{}, ErrSceneIsTemplate
	}
	found.Steps = flattenSceneSteps(scenesById, found.Steps, 1, map[string]bool{found.Id: true})
	return m.runSceneDef(ctx, found, actor), nil
}

func (m *Manager) runSceneDef(ctx context.Context, sc model.Scene, actor string) RunInfo {
	if ctx == nil {
		ctx = m.runContext()
	}
	name := sc.Name
	if name == "" {
		name = sc.Id
	}

	var prevCancelled *RunInfo
	m.mu.Lock()
	if old, ok := m.runs[sc.Id]; ok {
		if old.timer != nil {
			old.timer.Stop()
		}
		old.done = true
		info := old.info
		prevCancelled = &info
		delete(m.runs, sc.Id)
	}
	m.runSeq++
	seq := m.runSeq
	run := &sceneRun{
		runSeq: seq,
		scene:  sc,
		info: RunInfo{
			SceneId:     sc.Id,
			SceneName:   name,
			Actor:       actor,
			StartedAtMs: m.clock.Now().UnixMilli(),
			TotalSteps:  len(sc.Steps),
		},
	}
	m.runs[sc.Id] = run
	startInfo := run.info
	m.mu.Unlock()

	if prevCancelled != nil {
		m.publishRun("cancelled", *prevCancelled, "")
	}
	m.publishRun("started", startInfo, "")
	return m.advanceRun(ctx, sc.Id, seq, 0, false)
}

func (m *Manager) advanceRun(ctx context.Context, runKey string, seq uint64, startIdx int, waited bool) RunInfo {
	var lastInfo RunInfo
	for idx := startIdx; ; idx++ {
		m.mu.Lock()
		run := m.runs[runKey]
		if run == nil || run.runSeq != seq || run.done {
			m.mu.Unlock()
			return lastInfo
		}
		lastInfo = run.info
		if idx >= len(run.scene.Steps) {
			run.done = true
			delete(m.runs, runKey)
			m.mu.Unlock()
			m.publishRun("completed", lastInfo, "")
			return lastInfo
		}
		step := run.scene.Steps[idx]
		if step.DelayMs > 0 && !(idx == startIdx && waited) {
			nextIdx := idx
			run.timer = m.clock.AfterFunc(time.Duration(step.DelayMs)*time.Millisecond, func() {
				m.advanceRun(m.runContext(), runKey, seq, nextIdx, true)
			})
			m.mu.Unlock()
			return lastInfo
		}
		actor := run.info.Actor
		sceneId := run.scene.Id
		m.mu.Unlock()

		stepErr := m.execStep(ctx, step, actor, "scene:"+sceneId)

		m.mu.Lock()
		run = m.runs[runKey]
		if run == nil || run.runSeq != seq || run.done {
			m.mu.Unlock()
			return lastInfo
		}
		run.info.CompletedSteps++
		lastInfo = run.info
		if idx+1 >= len(run.scene.Steps) {
			run.done = true
			delete(m.runs, runKey)
			m.mu.Unlock()
			m.publishRun("completed", lastInfo, stepErr)
			return lastInfo
		}
		m.mu.Unlock()
		m.publishRun("progress", lastInfo, stepErr)
	}
}

func (m *Manager) CancelScene(sceneId string) bool {
	m.mu.Lock()
	run := m.runs[sceneId]
	if run == nil {
		m.mu.Unlock()
		return false
	}
	if run.timer != nil {
		run.timer.Stop()
	}
	run.done = true
	info := run.info
	delete(m.runs, sceneId)
	m.mu.Unlock()

	m.publishRun("cancelled", info, "")
	return true
}

func (m *Manager) CancelAll() int {
	m.mu.Lock()
	cancelled := make([]RunInfo, 0, len(m.runs))
	for id, run := range m.runs {
		if run.timer != nil {
			run.timer.Stop()
		}
		run.done = true
		cancelled = append(cancelled, run.info)
		delete(m.runs, id)
	}
	m.mu.Unlock()

	for _, info := range cancelled {
		m.publishRun("cancelled", info, "")
	}
	return len(cancelled)
}

func (m *Manager) ActiveRuns() []RunInfo {
	m.mu.Lock()
	out := make([]RunInfo, 0, len(m.runs))
	for _, run := range m.runs {
		if !run.done {
			out = append(out, run.info)
		}
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAtMs != out[j].StartedAtMs {
			return out[i].StartedAtMs < out[j].StartedAtMs
		}
		return out[i].SceneId < out[j].SceneId
	})
	return out
}

func (m *Manager) scheduleNextTickLocked() {
	if !m.started {
		return
	}
	now := m.clock.Now()
	nextMin := now.Truncate(time.Minute).Add(time.Minute)
	m.schedTimer = m.clock.AfterFunc(nextMin.Sub(now), m.onScheduleTick)
}

func (m *Manager) onScheduleTick() {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	var toFire []model.Schedule
	for _, sch := range m.auto.Schedules {
		if !sch.Enabled {
			continue
		}
		localNow := now.In(m.locFor(sch.Timezone))
		if !hasInt(sch.Days, isoWeekday(localNow)) || localNow.Format("15:04") != sch.Time {
			continue
		}
		minKey := localNow.Format("2006-01-02 15:04")
		if m.lastFiredMin[sch.Id] == minKey {
			continue
		}
		m.lastFiredMin[sch.Id] = minKey
		toFire = append(toFire, sch)
	}
	m.scheduleNextTickLocked()
	m.mu.Unlock()

	for _, sch := range toFire {
		actor := "schedule:" + sch.Id
		if strings.TrimSpace(sch.SceneId) != "" {
			_, _ = m.runSceneById(m.runContext(), sch.SceneId, actor, true)
		} else {
			m.execStep(m.runContext(), model.SceneStep{Target: sch.Target, Value: sch.Value}, actor, actor)
		}
	}
}

func (m *Manager) OnStateChange(moduleId string, _ model.State, curr model.State) {
	m.mu.Lock()
	var immediate []model.Rule
	for _, r := range m.auto.Rules {
		if !r.Enabled {
			continue
		}
		wMod, wEnt, ok := parseTarget(r.WhenEntity)
		if !ok || wMod != moduleId {
			continue
		}
		rs := m.ruleStateLocked(r.Id)
		if !evalOp(curr.Values[wEnt], r.WhenOp, r.WhenValue) {
			rs.wasMatch = false
			if rs.holdTimer != nil {
				rs.holdTimer.Stop()
				rs.holdTimer = nil
				rs.holdSeq++
			}
			continue
		}
		if rs.wasMatch {
			continue
		}
		rs.wasMatch = true
		if r.ForMs > 0 {
			rs.holdSeq++
			seq := rs.holdSeq
			ruleId := r.Id
			rs.holdTimer = m.clock.AfterFunc(time.Duration(r.ForMs)*time.Millisecond, func() {
				m.onRuleHoldFired(ruleId, seq)
			})
		} else {
			immediate = append(immediate, r)
		}
	}
	m.mu.Unlock()

	for _, r := range immediate {
		m.tryFireRule(r)
	}
}

func (m *Manager) onRuleHoldFired(ruleId string, seq uint64) {
	m.mu.Lock()
	var found *model.Rule
	for i := range m.auto.Rules {
		if m.auto.Rules[i].Id == ruleId && m.auto.Rules[i].Enabled {
			cp := m.auto.Rules[i]
			found = &cp
			break
		}
	}
	rs := m.ruleStates[ruleId]
	if found == nil || rs == nil || !rs.wasMatch || rs.holdSeq != seq {
		m.mu.Unlock()
		return
	}
	rs.holdTimer = nil
	m.mu.Unlock()

	m.tryFireRule(*found)
}

func (m *Manager) tryFireRule(r model.Rule) {
	if !m.guardsPass(r.Guards) {
		return
	}
	m.mu.Lock()
	now := m.clock.Now()
	rs := m.ruleStateLocked(r.Id)
	if r.CooldownMs > 0 && !rs.lastFired.IsZero() && now.Sub(rs.lastFired) < time.Duration(r.CooldownMs)*time.Millisecond {
		m.mu.Unlock()
		return
	}
	rs.lastFired = now
	m.mu.Unlock()

	actor := "rule:" + r.Id
	if strings.TrimSpace(r.ThenSceneId) != "" {
		_, _ = m.runSceneById(m.runContext(), r.ThenSceneId, actor, true)
		return
	}
	m.mu.Lock()
	scenesById := m.scenesByIdLocked()
	m.mu.Unlock()
	sc := model.Scene{
		Id:    actor,
		Name:  r.Name,
		Steps: flattenSceneSteps(scenesById, r.ThenSteps, 1, map[string]bool{}),
	}
	m.runSceneDef(m.runContext(), sc, actor)
}

func (m *Manager) guardsPass(guards []model.RuleGuard) bool {
	now := m.clock.Now().In(m.defaultLoc)
	for _, g := range guards {
		switch g.Type {
		case "time":
			if !inTimeWindow(now, g.After, g.Before) {
				return false
			}
		case "entity":
			modId, entId, ok := parseTarget(g.Entity)
			if !ok {
				return false
			}
			mod, exists := m.reg.GetModule(modId)
			if !exists || !mod.Online {
				return false
			}
			if !evalOp(mod.State.Values[entId], g.Op, g.Value) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (m *Manager) execStep(ctx context.Context, step model.SceneStep, actor, action string) string {
	modId, entId, ok := parseTarget(step.Target)
	if !ok {
		return ""
	}
	res, err := m.reg.Command(ctx, modId, model.CommandRequest{
		Entity: entId,
		Value:  step.Value,
		Actor:  actor,
	})
	outcome := res.Outcome
	if outcome == "" {
		if err != nil {
			outcome = "error"
		} else if res.Ok {
			outcome = "applied"
		} else {
			outcome = "rejected"
		}
	}
	detail := entId
	if step.Value != nil {
		detail = fmt.Sprintf("%s=%v", entId, step.Value)
	}
	if res.Reason != "" {
		detail += " (" + res.Reason + ")"
	} else if err != nil {
		detail += " (" + err.Error() + ")"
	}
	_ = m.store.AppendAudit([]model.AuditEvent{{
		TimestampMs: m.clock.Now().UnixMilli(),
		Actor:       actor,
		ModuleId:    modId,
		Action:      action,
		Outcome:     outcome,
		Detail:      detail,
	}})
	if outcome != "applied" && outcome != "queued" {
		if res.Reason != "" {
			return fmt.Sprintf("%s.%s %s (%s)", modId, entId, outcome, res.Reason)
		}
		return fmt.Sprintf("%s.%s %s", modId, entId, outcome)
	}
	return ""
}

func (m *Manager) publishRun(status string, info RunInfo, stepErr string) {
	if m.broker != nil {
		payload := map[string]any{"status": status, "run": info}
		if stepErr != "" {
			payload["stepError"] = stepErr
		}
		m.broker.Publish(broker.Event{Type: "scene_run", Data: payload})
	}
}

func (m *Manager) ruleStateLocked(ruleId string) *ruleState {
	rs, ok := m.ruleStates[ruleId]
	if !ok {
		rs = &ruleState{}
		m.ruleStates[ruleId] = rs
	}
	return rs
}

func (m *Manager) locFor(tz string) *time.Location {
	if tz = strings.TrimSpace(tz); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return m.defaultLoc
}

func (m *Manager) runContext() context.Context {
	m.mu.Lock()
	ctx := m.rootCtx
	m.mu.Unlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func hasInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
