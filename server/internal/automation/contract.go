package automation

import (
	"context"
	"errors"
	"hub/server/internal/model"
	"time"
)

var (
	ErrSceneNotFound   = errors.New("scene not found")
	ErrSceneIsTemplate = errors.New("template scene cannot be run directly")
)

type Timer interface {
	Stop() bool
}

type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, fn func()) Timer
}

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

func (RealClock) AfterFunc(d time.Duration, fn func()) Timer {
	return time.AfterFunc(d, fn)
}

type RunInfo struct {
	SceneId        string `json:"sceneId"`
	SceneName      string `json:"sceneName"`
	Actor          string `json:"actor"`
	StartedAtMs    int64  `json:"startedAtMs"`
	TotalSteps     int    `json:"totalSteps"`
	CompletedSteps int    `json:"completedSteps"`
}

type Engine interface {
	Start(ctx context.Context) error
	Stop()
	Reload() error
	RunScene(ctx context.Context, sceneId, actor string) (RunInfo, error)
	CancelScene(sceneId string) bool
	CancelAll() int
	ActiveRuns() []RunInfo
	OnStateChange(moduleId string, prev, curr model.State)
}
