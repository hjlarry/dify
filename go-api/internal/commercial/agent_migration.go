package commercial

import "context"

type AgentRoleMigration struct {
	ID       string   `json:"role_id"`
	Name     string   `json:"role_name"`
	Added    []string `json:"added_keys"`
	Removed  []string `json:"removed_keys"`
	Policies []string `json:"bound_policies"`
	Skipped  string   `json:"skipped"`
}

type AgentMigrationReport struct {
	Roles     []AgentRoleMigration `json:"roles"`
	Templates []AgentRoleMigration `json:"role_templates"`
}

type AgentMigrations interface {
	BindCreator(ctx context.Context, target AccessTarget) (PolicyMembers, error)
	MigrateAgentRoles(ctx context.Context, tenant string, apply bool) (AgentMigrationReport, error)
	ConfiguredAgents(ctx context.Context, tenant string, agents []string) (map[string]bool, error)
}

func (CommunityPorts) MigrateAgentRoles(context.Context, string, bool) (AgentMigrationReport, error) {
	return AgentMigrationReport{}, ErrRBACUnavailable
}
func (CommunityPorts) ConfiguredAgents(context.Context, string, []string) (map[string]bool, error) {
	return nil, ErrRBACUnavailable
}

func (CommunityPorts) BindCreator(context.Context, AccessTarget) (PolicyMembers, error) {
	return PolicyMembers{}, ErrRBACUnavailable
}
