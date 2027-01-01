package automation

import (
	"context"
	"errors"
	"hub/server/internal/broker"
	"hub/server/internal/model"
	"hub/server/internal/registry"
	"hub/server/internal/store"
	"sync"
	"testing"
	"time"
)

type fakeTimer struct {
	mu      *sync.Mutex
	fireAt  time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (ft *fakeTimer) Stop() bool {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if ft.stopped || ft.fired {
		return false
	}
	ft.stopped = true
	return true
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (fc *fakeClock) Now() time.Time {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.now
}

func (fc *fakeClock) AfterFunc(d time.Duration, fn func()) Timer {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	ft := &fakeTimer{mu: &fc.mu, fireAt: fc.now.Add(d), fn: fn}
	fc.timers = append(fc.timers, ft)
	return ft
}

func (fc *fakeClock) Advance(d time.Duration) {
	fc.mu.Lock()
	target := fc.now.Add(d)
	fc.mu.Unlock()

	for {
		fc.mu.Lock()
		bestIdx := -1
		for i, ft := range fc.timers {
			if ft.stopped || ft.fired || ft.fireAt.After(target) {
				continue
			}
			if bestIdx == -1 || ft.fireAt.Before(fc.timers[bestIdx].fireAt) {
				bestIdx = i
			}
		}
		if bestIdx == -1 {
			fc.now = target
			fc.mu.Unlock()
			return
		}
		ft := fc.timers[bestIdx]
		ft.fired = true
		fc.now = ft.fireAt
		fn := ft.fn
		fc.mu.Unlock()
		fn()
	}
}

func (fc *fakeClock) Jump(d time.Duration) {
	fc.mu.Lock()
	fc.now = fc.now.Add(d)
	now := fc.now
	var due []func()
	for _, ft := range fc.timers {
		if !ft.stopped && !ft.fired && !ft.fireAt.After(now) {
			ft.fired = true
			due = append(due, ft.fn)
		}
	}
	fc.mu.Unlock()
	for _, fn := range due {
		fn()
	}
}

type recordedCmd struct {
	ModuleId string
	Entity   string
	Value    any
	Actor    string
	At       time.Time
}

type fakeRegistry struct {
	mu       sync.Mutex
	clock    Clock
	states   map[string]model.State
	offline  map[string]bool
	cmds     []recordedCmd
	onChange registry.StateChangeHandler
}

func newFakeRegistry(clk Clock) *fakeRegistry {
	return &fakeRegistry{
		clock:   clk,
		states:  map[string]model.State{},
		offline: map[string]bool{},
	}
}

func (fr *fakeRegistry) Start(context.Context) error         { return nil }
func (fr *fakeRegistry) Reload() error                       { return nil }
func (fr *fakeRegistry) Stop()                               {}
func (fr *fakeRegistry) Snapshot() registry.RegistrySnapshot { return registry.RegistrySnapshot{} }
func (fr *fakeRegistry) Probe(context.Context, string, string) (*model.Manifest, error) {
	return nil, nil
}

func (fr *fakeRegistry) SetStateChangeHandler(fn registry.StateChangeHandler) {
	fr.mu.Lock()
	fr.onChange = fn
	fr.mu.Unlock()
}

func (fr *fakeRegistry) GetModule(id string) (registry.ModuleSnapshot, bool) {
	fr.mu.Lock()
	defer fr.mu.Unlock()
	st, ok := fr.states[id]
	if !ok {
		return registry.ModuleSnapshot{}, false
	}
	return registry.ModuleSnapshot{Online: !fr.offline[id], State: st}, true
}

func (fr *fakeRegistry) Command(_ context.Context, moduleId string, req model.CommandRequest) (model.CommandResult, error) {
	fr.mu.Lock()
	fr.cmds = append(fr.cmds, recordedCmd{
		ModuleId: moduleId,
		Entity:   req.Entity,
		Value:    req.Value,
		Actor:    req.Actor,
		At:       fr.clock.Now(),
	})
	isOff := fr.offline[moduleId]
	fr.mu.Unlock()
	if isOff {
		return model.CommandResult{Ok: false, Outcome: "offline", Reason: "unreachable"}, nil
	}
	return model.CommandResult{Ok: true, Outcome: "applied"}, nil
}

func (fr *fakeRegistry) setState(moduleId string, vals map[string]any) {
	fr.mu.Lock()
	prev := fr.states[moduleId]
	curr := model.State{Values: vals, UpdatedAtMs: fr.clock.Now().UnixMilli()}
	fr.states[moduleId] = curr
	cb := fr.onChange
	fr.mu.Unlock()
	if cb != nil {
		cb(moduleId, prev, curr)
	}
}

func (fr *fakeRegistry) commands() []recordedCmd {
	fr.mu.Lock()
	defer fr.mu.Unlock()
	return append([]recordedCmd(nil), fr.cmds...)
}

func newTestEngine(t *testing.T, start time.Time, auto *model.Automations) (*Manager, *fakeClock, *fakeRegistry, *store.JSONStore) {
	t.Helper()
	st, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	if err := st.SaveAutomations(auto); err != nil {
		t.Fatalf("SaveAutomations: %v", err)
	}
	clk := newFakeClock(start)
	reg := newFakeRegistry(clk)
	eng := NewManager(st, reg, broker.New(), "America/Vancouver", clk)
	reg.SetStateChangeHandler(eng.OnStateChange)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(eng.Stop)
	return eng, clk, reg, st
}

func TestSceneRelativeDelaysAndPartialFailure(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	auto := &model.Automations{
		Scenes: []model.Scene{{
			Id:   "evening",
			Name: "Evening",
			Steps: []model.SceneStep{
				{Target: "rgb-wol.power", Value: true, DelayMs: 0},
				{Target: "speaker.vol", Value: 30, DelayMs: 5000},
				{Target: "rgb-wol.brightness", Value: 40, DelayMs: 3000},
			},
		}},
	}
	eng, clk, reg, st := newTestEngine(t, t0, auto)
	reg.offline["speaker"] = true

	info, err := eng.RunScene(context.Background(), "evening", "hub:ts:idea-s3")
	if err != nil {
		t.Fatalf("RunScene: %v", err)
	}
	if info.CompletedSteps != 1 || info.TotalSteps != 3 {
		t.Fatalf("initial run = %+v, want 1/3", info)
	}

	clk.Advance(4 * time.Second)
	if len(reg.commands()) != 1 {
		t.Fatalf("expected only step 0 before 5s, got %d", len(reg.commands()))
	}

	clk.Advance(1 * time.Second) // +5s: offline speaker step runs
	if len(reg.commands()) != 2 {
		t.Fatalf("expected step 1 at +5s, got %d", len(reg.commands()))
	}

	clk.Advance(2 * time.Second) // +7s: step 2 waits +3s relative to step 1 (+8s total)
	if len(reg.commands()) != 2 {
		t.Fatalf("step 2 fired too early at +7s")
	}

	clk.Advance(1 * time.Second) // +8s: step 2 completes despite step 1 offline
	cmds := reg.commands()
	if len(cmds) != 3 || cmds[2].Entity != "brightness" || !cmds[2].At.Equal(t0.Add(8*time.Second)) {
		t.Fatalf("unexpected commands: %+v", cmds)
	}
	if len(eng.ActiveRuns()) != 0 {
		t.Fatalf("expected 0 active runs, got %+v", eng.ActiveRuns())
	}
	audit, _ := st.ReadAuditTail("", 10)
	if len(audit) != 3 || audit[1].Outcome != "offline" || audit[2].Outcome != "applied" {
		t.Fatalf("unexpected audit: %+v", audit)
	}
}

func TestSceneCancelSupersedeAndCancelAll(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	auto := &model.Automations{
		Scenes: []model.Scene{
			{Id: "a", Steps: []model.SceneStep{
				{Target: "rgb-wol.power", Value: true},
				{Target: "rgb-wol.brightness", Value: 10, DelayMs: 5000},
			}},
			{Id: "b", Steps: []model.SceneStep{
				{Target: "netlock.all.lock", Value: 30},
				{Target: "rgb-wol.color", Value: "#ffb366", DelayMs: 5000},
			}},
		},
	}
	eng, clk, reg, _ := newTestEngine(t, t0, auto)

	// Supersede same scene: run a at t=0, re-run a at t=2s -> delayed step fires at t=7s (not t=5s).
	_, _ = eng.RunScene(context.Background(), "a", "hub:cli")
	clk.Advance(2 * time.Second)
	_, _ = eng.RunScene(context.Background(), "a", "hub:cli")
	clk.Advance(3 * time.Second) // t=5s
	if len(reg.commands()) != 2 {
		t.Fatalf("superseded scene a fired at t=5s: %+v", reg.commands())
	}
	clk.Advance(2 * time.Second) // t=7s
	if len(reg.commands()) != 3 {
		t.Fatalf("new scene a did not fire at t=7s: %+v", reg.commands())
	}

	// Independent concurrent scenes + CancelScene(a) leaves b running.
	_, _ = eng.RunScene(context.Background(), "a", "hub:cli")
	_, _ = eng.RunScene(context.Background(), "b", "hub:cli")
	if len(eng.ActiveRuns()) != 2 {
		t.Fatalf("want 2 active runs, got %d", len(eng.ActiveRuns()))
	}
	if !eng.CancelScene("a") {
		t.Fatalf("CancelScene(a) = false, want true")
	}
	clk.Advance(5 * time.Second)
	cmds := reg.commands()
	if cmds[len(cmds)-1].Entity != "color" {
		t.Fatalf("expected only scene b delayed step to complete, got %+v", cmds)
	}

	// CancelAll stops every active scene.
	_, _ = eng.RunScene(context.Background(), "a", "hub:cli")
	_, _ = eng.RunScene(context.Background(), "b", "hub:cli")
	before := len(reg.commands())
	if n := eng.CancelAll(); n != 2 {
		t.Fatalf("CancelAll() = %d, want 2", n)
	}
	clk.Advance(10 * time.Second)
	if len(reg.commands()) != before {
		t.Fatalf("delayed steps fired after CancelAll")
	}
}

func TestScheduleTimezoneAndSkipMissedRuns(t *testing.T) {
	loc, _ := time.LoadLocation("America/Vancouver")
	start := time.Date(2026, 12, 28, 20, 29, 0, 0, loc) // Monday 20:29 PST
	auto := &model.Automations{
		Schedules: []model.Schedule{{
			Id:       "evening-off",
			Enabled:  true,
			Days:     []int{1},
			Time:     "20:30",
			Timezone: "America/Vancouver",
			Target:   "rgb-wol.power",
			Value:    false,
		}},
	}
	_, clk, reg, _ := newTestEngine(t, start, auto)

	clk.Advance(1 * time.Minute) // 20:30:00 -> fires once
	if len(reg.commands()) != 1 || reg.commands()[0].Actor != "schedule:evening-off" {
		t.Fatalf("expected 1 schedule command, got %+v", reg.commands())
	}
	clk.Advance(30 * time.Second) // 20:30:30 -> must not re-fire
	if len(reg.commands()) != 1 {
		t.Fatalf("schedule fired twice in same minute")
	}

	// Simulate 2-hour sleep jumping over 20:30 on a fresh engine: missed run is skipped.
	_, clk2, reg2, _ := newTestEngine(t, start, auto)
	clk2.Jump(2 * time.Hour)
	if len(reg2.commands()) != 0 {
		t.Fatalf("missed schedule should be skipped after sleep jump, got %+v", reg2.commands())
	}
}

func TestRuleEdgeTriggerForHoldAndFlapReset(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	auto := &model.Automations{
		Rules: []model.Rule{{
			Id:         "enter",
			Enabled:    true,
			WhenEntity: "presence.occupied",
			WhenOp:     "eq",
			WhenValue:  true,
			ForMs:      2000,
			ThenSteps:  []model.SceneStep{{Target: "rgb-wol.power", Value: true}},
		}},
	}
	_, clk, reg, _ := newTestEngine(t, t0, auto)

	// Flap before 2s hold completes -> must not fire.
	reg.setState("presence", map[string]any{"occupied": true})
	clk.Advance(1 * time.Second)
	reg.setState("presence", map[string]any{"occupied": false})
	clk.Advance(3 * time.Second)
	if len(reg.commands()) != 0 {
		t.Fatalf("flapping rule fired: %+v", reg.commands())
	}

	// Hold true for full 2s -> fires once.
	reg.setState("presence", map[string]any{"occupied": true})
	clk.Advance(2 * time.Second)
	if len(reg.commands()) != 1 {
		t.Fatalf("expected 1 fire after hold, got %d", len(reg.commands()))
	}

	// Steady true update -> edge-triggered, must not fire again.
	reg.setState("presence", map[string]any{"occupied": true})
	clk.Advance(5 * time.Second)
	if len(reg.commands()) != 1 {
		t.Fatalf("steady state re-triggered rule")
	}
}

func TestRuleGuardsAndCooldown(t *testing.T) {
	loc, _ := time.LoadLocation("America/Vancouver")
	tDay := time.Date(2026, 12, 28, 14, 0, 0, 0, loc)
	auto := &model.Automations{
		Scenes: []model.Scene{{
			Id:    "night-glow",
			Steps: []model.SceneStep{{Target: "rgb-wol.power", Value: true}},
		}},
		Rules: []model.Rule{{
			Id:         "night-entry",
			Enabled:    true,
			WhenEntity: "presence.occupied",
			WhenOp:     "eq",
			WhenValue:  true,
			CooldownMs: int64((30 * time.Minute) / time.Millisecond),
			Guards: []model.RuleGuard{
				{Type: "entity", Entity: "rgb-wol.power", Op: "eq", Value: false},
				{Type: "time", After: "22:00", Before: "06:00"},
			},
			ThenSceneId: "night-glow",
		}},
	}
	_, clk, reg, _ := newTestEngine(t, tDay, auto)
	reg.setState("rgb-wol", map[string]any{"power": false})

	// 14:00 -> blocked by time guard (22:00..06:00).
	reg.setState("presence", map[string]any{"occupied": true})
	if len(reg.commands()) != 0 {
		t.Fatalf("daytime trigger should be blocked by time guard")
	}
	reg.setState("presence", map[string]any{"occupied": false})

	// 23:00 with rgb-wol.power=true -> blocked by entity guard.
	clk.Jump(9 * time.Hour)
	reg.setState("rgb-wol", map[string]any{"power": true})
	reg.setState("presence", map[string]any{"occupied": true})
	if len(reg.commands()) != 0 {
		t.Fatalf("trigger should be blocked when rgb-wol.power is true")
	}
	reg.setState("presence", map[string]any{"occupied": false})

	// 23:00 with rgb-wol.power=false -> fires!
	reg.setState("rgb-wol", map[string]any{"power": false})
	reg.setState("presence", map[string]any{"occupied": true})
	if len(reg.commands()) != 1 {
		t.Fatalf("expected rule to fire at 23:00, got %d", len(reg.commands()))
	}
	reg.setState("presence", map[string]any{"occupied": false})

	// 23:10 (inside 30m cooldown) -> suppressed.
	clk.Jump(10 * time.Minute)
	reg.setState("presence", map[string]any{"occupied": true})
	if len(reg.commands()) != 1 {
		t.Fatalf("rule fired inside cooldown")
	}
	reg.setState("presence", map[string]any{"occupied": false})

	// 01:00 next day (past cooldown, wrapped past midnight inside 22:00..06:00) -> fires again!
	clk.Jump(110 * time.Minute)
	reg.setState("presence", map[string]any{"occupied": true})
	if len(reg.commands()) != 2 {
		t.Fatalf("expected second fire at 01:00 after cooldown, got %d", len(reg.commands()))
	}
}

func TestSceneProgressAndStepErrorEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	st, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	_ = st.SaveAutomations(&model.Automations{
		Scenes: []model.Scene{{
			Id:   "seq",
			Name: "Seq",
			Steps: []model.SceneStep{
				{Target: "rgb-wol.power", Value: true, DelayMs: 0},
				{Target: "speaker.vol", Value: 30, DelayMs: 2000},
				{Target: "rgb-wol.brightness", Value: 40, DelayMs: 2000},
			},
		}},
	})
	clk := newFakeClock(t0)
	reg := newFakeRegistry(clk)
	reg.offline["speaker"] = true
	br := broker.New()
	ch, unsub := br.Subscribe(16)
	defer unsub()

	eng := NewManager(st, reg, br, "UTC", clk)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer eng.Stop()

	_, _ = eng.RunScene(context.Background(), "seq", "hub:cli")
	clk.Advance(4 * time.Second)

	var statuses []string
	var gotStepErr string
	for len(ch) > 0 {
		ev := <-ch
		if ev.Type != "scene_run" {
			continue
		}
		m := ev.Data.(map[string]any)
		statuses = append(statuses, m["status"].(string))
		if se, ok := m["stepError"].(string); ok && se != "" {
			gotStepErr = se
		}
	}
	if len(statuses) != 4 || statuses[0] != "started" || statuses[1] != "progress" || statuses[2] != "progress" || statuses[3] != "completed" {
		t.Fatalf("statuses = %v, want [started progress progress completed]", statuses)
	}
	if gotStepErr == "" {
		t.Fatalf("expected non-empty stepError for offline speaker step")
	}
}

func TestDottedEntityIdsInSceneAndRule(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	auto := &model.Automations{
		Scenes: []model.Scene{{
			Id: "lockdown",
			Steps: []model.SceneStep{
				{Target: "netlock.default.freeze", Value: 60},
			},
		}},
		Rules: []model.Rule{{
			Id:          "watch-blocked",
			Enabled:     true,
			WhenEntity:  "netlock.suspend_active",
			WhenOp:      "eq",
			WhenValue:   true,
			ThenSceneId: "lockdown",
		}},
	}
	eng, _, reg, _ := newTestEngine(t, t0, auto)

	if _, err := eng.RunScene(context.Background(), "lockdown", "hub:cli"); err != nil {
		t.Fatalf("RunScene(lockdown): %v", err)
	}
	cmds := reg.commands()
	if len(cmds) != 1 || cmds[0].ModuleId != "netlock" || cmds[0].Entity != "default.freeze" || cmds[0].Value != float64(60) {
		t.Fatalf("unexpected dotted scene command: %+v", cmds)
	}

	reg.setState("netlock", map[string]any{"suspend_active": true})
	cmds = reg.commands()
	if len(cmds) != 2 || cmds[1].ModuleId != "netlock" || cmds[1].Entity != "default.freeze" {
		t.Fatalf("expected dotted rule to dispatch scene, got %+v", cmds)
	}
}

func TestNestedScenesTemplateAndSchedule(t *testing.T) {
	loc, err := time.LoadLocation("America/Vancouver")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	t0 := time.Date(2026, 12, 28, 21, 59, 0, 0, loc) // Monday 21:59 local
	auto := &model.Automations{
		Scenes: []model.Scene{
			{
				Id:       "tpl",
				Name:     "Dim Template",
				Template: true,
				Steps: []model.SceneStep{
					{Target: "rgb-wol.power", Value: true, DelayMs: 1000},
					{Target: "rgb-wol.brightness", Value: 25, DelayMs: 2000},
				},
			},
			{
				Id:   "bedtime",
				Name: "Bedtime",
				Steps: []model.SceneStep{
					{Target: "netlock.default.lock", Value: 60, DelayMs: 0},
					{SceneId: "tpl", DelayMs: 3000},
				},
			},
		},
		Schedules: []model.Schedule{
			{
				Id:      "nightly-tpl",
				Name:    "Nightly Template",
				Enabled: true,
				Days:    []int{1},
				Time:    "22:00",
				SceneId: "tpl",
			},
		},
	}
	eng, clk, reg, _ := newTestEngine(t, t0, auto)

	if _, err := eng.RunScene(context.Background(), "tpl", "hub:web"); !errors.Is(err, ErrSceneIsTemplate) {
		t.Fatalf("RunScene(tpl) err = %v, want ErrSceneIsTemplate", err)
	}
	if len(reg.commands()) != 0 {
		t.Fatalf("expected 0 commands after rejected template run, got %+v", reg.commands())
	}

	info, err := eng.RunScene(context.Background(), "bedtime", "hub:web")
	if err != nil {
		t.Fatalf("RunScene(bedtime): %v", err)
	}
	if info.TotalSteps != 3 || info.CompletedSteps != 1 {
		t.Fatalf("bedtime initial RunInfo = %+v, want 1/3", info)
	}

	// Outer delay 3000ms + inner first step delay 1000ms = 4000ms total.
	clk.Advance(3 * time.Second)
	if len(reg.commands()) != 1 {
		t.Fatalf("at +3s expected 1 command, got %+v", reg.commands())
	}
	clk.Advance(1 * time.Second)
	cmds := reg.commands()
	if len(cmds) != 2 || cmds[1].ModuleId != "rgb-wol" || cmds[1].Entity != "power" || cmds[1].Value != true {
		t.Fatalf("at +4s expected rgb-wol.power=true, got %+v", cmds)
	}
	clk.Advance(2 * time.Second)
	cmds = reg.commands()
	if len(cmds) != 3 || cmds[2].ModuleId != "rgb-wol" || cmds[2].Entity != "brightness" || cmds[2].Value != float64(25) {
		t.Fatalf("at +6s expected rgb-wol.brightness=25, got %+v", cmds)
	}
	if len(eng.ActiveRuns()) != 0 {
		t.Fatalf("expected bedtime run complete, active=%+v", eng.ActiveRuns())
	}

	// Advance to 22:00 (54s remaining from 21:59:06) + 3s for both template steps.
	clk.Advance(54 * time.Second)
	if len(reg.commands()) != 3 {
		t.Fatalf("at 22:00 expected inner 1s delay before first template command, got %+v", reg.commands())
	}
	clk.Advance(3 * time.Second)
	cmds = reg.commands()
	if len(cmds) != 5 || cmds[3].Entity != "power" || cmds[4].Entity != "brightness" {
		t.Fatalf("expected schedule to run template steps, got %+v", cmds)
	}
}
