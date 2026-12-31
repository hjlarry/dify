package httpclient

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (e *enterpriseClient) MigrateAgentRoles(ctx context.Context, tenant string, apply bool) (commercial.AgentMigrationReport, error) {
	var report commercial.AgentMigrationReport
	if !e.rbacEnabled || tenant == "" {
		return report, errScope
	}
	if err := e.rbac.request(ctx, "POST", "/rbac/migrations/agent-manage-roles", nil, inner(tenant, ""), map[string]bool{"apply": apply}, &report); err != nil {
		return commercial.AgentMigrationReport{}, err
	}
	for _, rows := range [][]commercial.AgentRoleMigration{report.Roles, report.Templates} {
		if rows == nil {
			return commercial.AgentMigrationReport{}, errResponse
		}
		for i, r := range rows {
			if r.ID == "" {
				return commercial.AgentMigrationReport{}, errResponse
			}
			rows[i].Added = normalizeList(r.Added)
			rows[i].Removed = normalizeList(r.Removed)
			rows[i].Policies = normalizeList(r.Policies)
		}
	}
	return report, nil
}

func (e *enterpriseClient) ConfiguredAgents(ctx context.Context, tenant string, agents []string) (map[string]bool, error) {
	if !e.rbacEnabled || tenant == "" || len(agents) == 0 {
		return nil, errScope
	}
	requested := make(map[string]bool, len(agents))
	for _, id := range agents {
		if id == "" || requested[id] {
			return nil, errScope
		}
		requested[id] = true
	}
	// A missing field must never be interpreted as a workspace of
	// uninitialized agents. Replacing an existing whitelist can broaden access.
	var reply struct {
		IDs []string `json:"configured_agent_ids"`
	}
	if err := e.rbac.request(ctx, "POST", "/rbac/migrations/agent-access-state", nil, inner(tenant, ""), map[string][]string{"agent_ids": agents}, &reply); err != nil {
		return nil, err
	}
	if reply.IDs == nil {
		return nil, errResponse
	}
	configured := make(map[string]bool, len(reply.IDs))
	for _, id := range reply.IDs {
		if !requested[id] || configured[id] {
			return nil, errResponse
		}
		configured[id] = true
	}
	return configured, nil
}
