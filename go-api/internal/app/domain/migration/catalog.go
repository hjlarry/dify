package migration

import "context"

type Tenant struct {
	Workspace
	Owner string
}

type App struct{ ID, Name, Mode string }

type ToolOption struct{ Kind, ID, Name, Alias string }

type Catalog interface {
	MigrationWorkflowPublished(ctx context.Context, tenant, app string) (bool, error)
	MigrationWorkflowToolID(ctx context.Context, tenant, app, name, id string) (string, error)
	MigrationMCPID(ctx context.Context, tenant, server, id string) (string, error)
	MigrationOperator(ctx context.Context, tenant, email string) (Operator, error)
	MigrationAppExists(ctx context.Context, tenant, app string) (bool, error)
	MigrationToolOptions(context.Context, string) ([]ToolOption, error)
	MigrationWorkspaces(context.Context, Workspace) ([]Tenant, error)
	MigrationApps(context.Context, string, Apps) ([]App, error)
}

type Operator struct{ AccountID, Email, Role string }

type Target struct {
	Workspace
	Operator
}
