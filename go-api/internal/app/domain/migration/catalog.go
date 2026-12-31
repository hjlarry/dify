package migration

import "context"

type Tenant struct {
	Workspace
	Owner string
}

type App struct{ ID, Name, Mode string }

type ToolOption struct{ Kind, ID, Name, Alias string }

type Catalog interface {
	MigrationToolOptions(context.Context, string) ([]ToolOption, error)
	MigrationWorkspaces(context.Context, Workspace) ([]Tenant, error)
	MigrationApps(context.Context, string, Apps) ([]App, error)
}
