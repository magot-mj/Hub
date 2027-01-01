package automation

import (
	"hub/server/internal/model"
	"strings"
	"testing"
)

func TestValidateAcceptsValidConfig(t *testing.T) {
	auto := &model.Automations{
		Scenes: []model.Scene{
			{
				Id:       "dim-base",
				Name:     "Dim Base",
				Template: true,
				Steps: []model.SceneStep{
					{Target: "rgb-wol.brightness", Value: 25, DelayMs: 0},
				},
			},
			{
				Id:   "evening",
				Name: "Evening",
				Steps: []model.SceneStep{
					{Target: "rgb-wol.power", Value: true, DelayMs: 0},
					{Target: "rgb-wol.color", Value: "#ffb366", DelayMs: 1500},
					{SceneId: "dim-base", DelayMs: 500},
					{Target: "netlock.all.lock", Value: 60, DelayMs: 0},
					{Target: "netlock.default.focus", Value: 60, DelayMs: 0},
					{Target: "netlock.default.blackout", Value: 30, DelayMs: 0},
					{Target: "netlock.default.freeze", Value: 30, DelayMs: 0},
					{Target: "netlock.default.restrict", Value: "com.maps", DelayMs: 0},
					{Target: "netlock.a.b.c.d.e", Value: true, DelayMs: 0},
				},
			},
		},
		Schedules: []model.Schedule{
			{
				Id:       "evening-lights",
				Name:     "Evening Lights",
				Enabled:  true,
				Days:     []int{1, 2, 3, 4, 5},
				Time:     "20:30",
				Timezone: "America/Vancouver",
				SceneId:  "evening",
			},
			{
				Id:      "dim-nightly",
				Name:    "Dim Nightly",
				Enabled: true,
				Days:    []int{1, 2, 3, 4, 5, 6, 7},
				Time:    "22:00",
				SceneId: "dim-base",
			},
			{
				Id:      "lights-off",
				Name:    "Lights Off",
				Enabled: true,
				Days:    []int{1, 2, 3, 4, 5, 6, 7},
				Time:    "23:45",
				Target:  "netlock.phones.lock",
				Value:   120,
			},
		},
		Rules: []model.Rule{
			{
				Id:         "enter-room",
				Name:       "Enter Room Evening",
				Enabled:    true,
				WhenEntity: "room.sensor.presence.occupied",
				WhenOp:     "eq",
				WhenValue:  true,
				ForMs:      1000,
				CooldownMs: 1800000,
				Guards: []model.RuleGuard{
					{Type: "entity", Entity: "netlock.internet_blocked", Op: "eq", Value: false},
					{Type: "entity", Entity: "netlock.suspend_active", Op: "eq", Value: false},
					{Type: "time", After: "22:00", Before: "06:00"},
				},
				ThenSceneId: "evening",
			},
		},
	}
	if err := Validate(auto); err != nil {
		t.Fatalf("Validate(valid) returned error: %v", err)
	}
}

func TestValidateRejectsInvalidConfigs(t *testing.T) {
	validScene := model.Scene{
		Id:    "s1",
		Steps: []model.SceneStep{{Target: "rgb-wol.power", Value: true}},
	}

	deepChain := make([]model.Scene, 10)
	for i := 0; i < 10; i++ {
		id := "c" + string(rune('0'+i))
		if i == 9 {
			deepChain[i] = model.Scene{Id: id, Steps: []model.SceneStep{{Target: "rgb-wol.power", Value: true}}}
		} else {
			deepChain[i] = model.Scene{Id: id, Steps: []model.SceneStep{{SceneId: "c" + string(rune('0'+i+1))}}}
		}
	}

	cases := []struct {
		name string
		auto *model.Automations
	}{
		{name: "nil", auto: nil},
		{name: "bad scene id", auto: &model.Automations{Scenes: []model.Scene{{Id: "Bad Id", Steps: validScene.Steps}}}},
		{name: "duplicate scene id", auto: &model.Automations{Scenes: []model.Scene{validScene, validScene}}},
		{name: "empty scene steps", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1"}}}},
		{name: "step neither target nor sceneId", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{DelayMs: 100}}}}}},
		{name: "step both target and sceneId", auto: &model.Automations{Scenes: []model.Scene{validScene, {Id: "s2", Steps: []model.SceneStep{{Target: "rgb-wol.power", SceneId: "s1"}}}}}},
		{name: "step sceneId with value", auto: &model.Automations{Scenes: []model.Scene{validScene, {Id: "s2", Steps: []model.SceneStep{{SceneId: "s1", Value: true}}}}}},
		{name: "step unknown sceneId", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{SceneId: "missing"}}}}}},
		{name: "self-referencing scene cycle", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{SceneId: "s1"}}}}}},
		{name: "two-scene cycle", auto: &model.Automations{Scenes: []model.Scene{
			{Id: "s1", Steps: []model.SceneStep{{SceneId: "s2"}}},
			{Id: "s2", Steps: []model.SceneStep{{SceneId: "s1"}}},
		}}},
		{name: "scene nesting depth exceeded", auto: &model.Automations{Scenes: deepChain}},
		{name: "bad step target", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "rgb-wol"}}}}}},
		{name: "target leading dot", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock..a"}}}}}},
		{name: "target trailing dot", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock.a."}}}}}},
		{name: "target double dot", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock.a..b"}}}}}},
		{name: "target uppercase segment", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock.Group.x"}}}}}},
		{name: "target too many segments", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock.a.b.c.d.e.f"}}}}}},
		{name: "target entity too long", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "netlock." + strings.Repeat("a", 64) + "." + strings.Repeat("b", 64)}}}}}},
		{name: "negative delayMs", auto: &model.Automations{Scenes: []model.Scene{{Id: "s1", Steps: []model.SceneStep{{Target: "rgb-wol.power", DelayMs: -1}}}}}},
		{name: "schedule invalid weekday", auto: &model.Automations{
			Scenes:    []model.Scene{validScene},
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{0}, Time: "08:00", SceneId: "s1"}},
		}},
		{name: "schedule duplicate weekday", auto: &model.Automations{
			Scenes:    []model.Scene{validScene},
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{1, 1}, Time: "08:00", SceneId: "s1"}},
		}},
		{name: "schedule bad time", auto: &model.Automations{
			Scenes:    []model.Scene{validScene},
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{1}, Time: "25:00", SceneId: "s1"}},
		}},
		{name: "schedule bad timezone", auto: &model.Automations{
			Scenes:    []model.Scene{validScene},
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{1}, Time: "08:00", Timezone: "Mars/Olympus", SceneId: "s1"}},
		}},
		{name: "schedule dangling scene", auto: &model.Automations{
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{1}, Time: "08:00", SceneId: "missing"}},
		}},
		{name: "schedule both scene and target", auto: &model.Automations{
			Scenes:    []model.Scene{validScene},
			Schedules: []model.Schedule{{Id: "sch1", Days: []int{1}, Time: "08:00", SceneId: "s1", Target: "rgb-wol.power"}},
		}},
		{name: "rule bad op", auto: &model.Automations{
			Scenes: []model.Scene{validScene},
			Rules:  []model.Rule{{Id: "r1", WhenEntity: "rgb-wol.power", WhenOp: "approx", ThenSceneId: "s1"}},
		}},
		{name: "rule bad time guard", auto: &model.Automations{
			Scenes: []model.Scene{validScene},
			Rules: []model.Rule{{
				Id:          "r1",
				WhenEntity:  "rgb-wol.power",
				WhenOp:      "eq",
				Guards:      []model.RuleGuard{{Type: "time", After: "9:00", Before: "17:00"}},
				ThenSceneId: "s1",
			}},
		}},
		{name: "rule unknown guard type", auto: &model.Automations{
			Scenes: []model.Scene{validScene},
			Rules: []model.Rule{{
				Id:          "r1",
				WhenEntity:  "rgb-wol.power",
				WhenOp:      "eq",
				Guards:      []model.RuleGuard{{Type: "weather"}},
				ThenSceneId: "s1",
			}},
		}},
		{name: "rule both scene and steps", auto: &model.Automations{
			Scenes: []model.Scene{validScene},
			Rules: []model.Rule{{
				Id:          "r1",
				WhenEntity:  "rgb-wol.power",
				WhenOp:      "eq",
				ThenSceneId: "s1",
				ThenSteps:   []model.SceneStep{{Target: "rgb-wol.power", Value: false}},
			}},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Validate(tc.auto); err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.name)
			}
		})
	}
}
