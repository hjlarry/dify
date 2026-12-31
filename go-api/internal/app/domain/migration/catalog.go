package migration

import "context"

type Tenant struct {
	Workspace
	Owner string
}

type App struct{ ID, Name, Mode string }

type Catalog interface {
	MigrationWorkspaces(context.Context, Workspace) ([]Tenant, error)
	MigrationApps(context.Context, string, Apps) ([]App, error)
}
