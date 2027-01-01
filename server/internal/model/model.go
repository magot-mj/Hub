package model

type VhostTarget struct {
	Host     string `json:"host"`
	Endpoint string `json:"endpoint"`
}

type ServerConfig struct {
	ListenHTTPS       string        `json:"listenHttps"`
	ListenHTTP        string        `json:"listenHttp"`
	ListenLocal       string        `json:"listenLocal"`
	PublicURL         string        `json:"publicUrl"`
	TLSCertPath       string        `json:"tlsCertPath"`
	TLSKeyPath        string        `json:"tlsKeyPath"`
	AdminToken        string        `json:"adminToken"`
	AdminPasswordHash string        `json:"adminPasswordHash"`
	TrustedAdminNodes []string      `json:"trustedAdminNodes"`
	Timezone          string        `json:"timezone"`
	Vhosts            []VhostTarget `json:"vhosts,omitempty"`
}

type ModuleConfig struct {
	Id             string `json:"id"`
	Class          string `json:"class"` // "device" (Class A) or "app" (Class B)
	Name           string `json:"name,omitempty"`
	Endpoint       string `json:"endpoint"`
	Enabled        bool   `json:"enabled"`
	PollSec        int    `json:"pollSec,omitempty"`
	BearerToken    string `json:"bearerToken,omitempty"`
	UIMode         string `json:"uiMode,omitempty"` // "esmodule" or "iframe"
	UIEntry        string `json:"uiEntry,omitempty"`
	ClassAEndpoint string `json:"classAEndpoint,omitempty"`
	KeepPrefix     bool   `json:"keepPrefix,omitempty"`
}

type ModuleLoadError struct {
	File  string `json:"file"`
	Id    string `json:"id,omitempty"`
	Error string `json:"error"`
}

type VisibleWhen struct {
	Entity string `json:"entity"`
	Eq     any    `json:"eq,omitempty"`
	Neq    any    `json:"neq,omitempty"`
}

type EnumOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Tone  string `json:"tone,omitempty"`
	Group string `json:"group,omitempty"`
	Color string `json:"color,omitempty"`
}

type Entity struct {
	Id          string       `json:"id"`
	Label       string       `json:"label"`
	Type        string       `json:"type"`   // bool | number | enum | string | trigger
	Access      string       `json:"access"` // ro | rw | wo
	Prominence  string       `json:"prominence,omitempty"`
	Widget      string       `json:"widget,omitempty"`
	Format      string       `json:"format,omitempty"`
	Tone        string       `json:"tone,omitempty"`
	Unit        string       `json:"unit,omitempty"`
	Min         *float64     `json:"min,omitempty"`
	Max         *float64     `json:"max,omitempty"`
	Step        *float64     `json:"step,omitempty"`
	Precision   *int         `json:"precision,omitempty"`
	Options     []EnumOption `json:"options,omitempty"`
	Pattern     string       `json:"pattern,omitempty"`
	MaxLen      int          `json:"maxLen,omitempty"`
	Confirm     bool         `json:"confirm,omitempty"`
	VisibleWhen *VisibleWhen `json:"visibleWhen,omitempty"`
	PathLabels  []string     `json:"pathLabels,omitempty"`
}

type Manifest struct {
	Id       string   `json:"id"`
	Name     string   `json:"name"`
	Group    string   `json:"group,omitempty"`
	Entities []Entity `json:"entities"`
}

type State struct {
	Values      map[string]any `json:"values"`
	UpdatedAtMs int64          `json:"updatedAtMs"`
}

type CommandRequest struct {
	Entity string `json:"entity"`
	Value  any    `json:"value,omitempty"`
	Actor  string `json:"actor,omitempty"`
}

type CommandResult struct {
	Ok      bool   `json:"ok"`
	Outcome string `json:"outcome"` // applied | queued | rejected | offline
	Reason  string `json:"reason,omitempty"`
	State   State  `json:"state"`
}

type SceneStep struct {
	Target  string `json:"target,omitempty"`  // "<moduleId>.<entityId>" (mutually exclusive with SceneId)
	SceneId string `json:"sceneId,omitempty"` // embedded Scene or Template id
	Value   any    `json:"value,omitempty"`
	DelayMs int64  `json:"delayMs,omitempty"`
}

type Scene struct {
	Id       string      `json:"id"`
	Name     string      `json:"name"`
	Template bool        `json:"template,omitempty"`
	Steps    []SceneStep `json:"steps"`
}

type Schedule struct {
	Id       string `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Days     []int  `json:"days"` // ISO weekday: 1=Mon .. 7=Sun
	Time     string `json:"time"` // "HH:MM"
	Timezone string `json:"timezone,omitempty"`
	SceneId  string `json:"sceneId,omitempty"`
	Target   string `json:"target,omitempty"`
	Value    any    `json:"value,omitempty"`
}

type RuleGuard struct {
	Type   string `json:"type"` // "entity" or "time"
	Entity string `json:"entity,omitempty"`
	Op     string `json:"op,omitempty"` // eq | neq | gt | gte | lt | lte
	Value  any    `json:"value,omitempty"`
	After  string `json:"after,omitempty"`  // "HH:MM" (supports midnight wrap)
	Before string `json:"before,omitempty"` // "HH:MM"
}

type Rule struct {
	Id          string      `json:"id"`
	Name        string      `json:"name"`
	Enabled     bool        `json:"enabled"`
	WhenEntity  string      `json:"whenEntity"`
	WhenOp      string      `json:"whenOp"`
	WhenValue   any         `json:"whenValue"`
	ForMs       int64       `json:"forMs,omitempty"`
	CooldownMs  int64       `json:"cooldownMs,omitempty"`
	Guards      []RuleGuard `json:"guards,omitempty"`
	ThenSceneId string      `json:"thenSceneId,omitempty"`
	ThenSteps   []SceneStep `json:"thenSteps,omitempty"`
}

type Automations struct {
	Scenes    []Scene    `json:"scenes"`
	Schedules []Schedule `json:"schedules"`
	Rules     []Rule     `json:"rules"`
}

type UIModuleOverride struct {
	Group string `json:"group,omitempty"`
	Label string `json:"label,omitempty"`
	Order int    `json:"order,omitempty"`
}

type UIConfig struct {
	Modules map[string]UIModuleOverride `json:"modules"`
}

type AuditEvent struct {
	TimestampMs int64  `json:"timestampMs"`
	Actor       string `json:"actor"`
	ModuleId    string `json:"moduleId,omitempty"`
	Action      string `json:"action"`
	Outcome     string `json:"outcome"` // applied | queued | rejected | offline | error
	Detail      string `json:"detail,omitempty"`
}
