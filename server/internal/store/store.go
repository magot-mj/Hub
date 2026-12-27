package store

import "hub/server/internal/model"

type Store interface {
	LoadConfig(defaultTZ string) (*model.ServerConfig, error)
	SaveConfig(cfg *model.ServerConfig) error

	LoadModules() ([]model.ModuleConfig, []model.ModuleLoadError, error)
	SaveModule(mod model.ModuleConfig) error
	DeleteModule(id string) error

	LoadAutomations() (*model.Automations, error)
	SaveAutomations(auto *model.Automations) error

	LoadUI() (*model.UIConfig, error)
	SaveUI(ui *model.UIConfig) error

	AppendAudit(events []model.AuditEvent) error
	ReadAuditTail(moduleID string, limit int) ([]model.AuditEvent, error)
}
