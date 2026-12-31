package usecase

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type AgentMigrationStore interface {
	MigrationMembers
	MigrationOwner(context.Context, string) (domain.MemberTarget, error)
	MigrationTenants(context.Context, string, int32) ([]string, error)
	MigrationAgents(context.Context, string, string, int32) ([]domain.LegacyAgent, error)
}

type AgentMigration struct {
	Tenant                         string
	Batch, AgentBatch, MemberBatch int
	Apply                          bool
	ReportRole                     func(string, commercial.AgentRoleMigration) error
	ReportAgent                    func(AgentAccessEvent) error
}

type AgentAccessEvent struct {
	Target   commercial.AccessTarget
	Agent    domain.LegacyAgent
	Previous commercial.ResourceWhitelist
	Skip     string
	Failure  error
}

type AgentMigrationResult struct {
	Tenants, Roles, SkippedRoles, Templates, Changed, Initialized, MissingScope int
}

func (c *Console) MigrateAgentPermissions(ctx context.Context, s AgentMigrationStore, o AgentMigration) (out AgentMigrationResult, err error) {
	for _, size := range []int{o.Batch, o.AgentBatch, o.MemberBatch} {
		if size < 1 || size > math.MaxInt32 {
			return out, errors.New("expected positive batch sizes")
		}
	}
	if o.ReportRole == nil || o.ReportAgent == nil {
		return out, errors.New("missing migration reporter")
	}
	templates := map[string]bool{}
	after := ""
	for {
		tenants := []string{o.Tenant}
		if o.Tenant == "" {
			tenants, err = s.MigrationTenants(ctx, after, int32(o.Batch))
			if err != nil {
				return out, err
			}
		}
		for _, tenant := range tenants {
			after = tenant
			out.Tenants++
			report, err := c.Enterprise.MigrateAgentRoles(ctx, tenant, o.Apply)
			if err != nil {
				return out, fmt.Errorf("migrate agent roles for workspace %s: %w", tenant, err)
			}
			for _, role := range report.Roles {
				out.Roles++
				if role.Skipped != "" {
					out.SkippedRoles++
				}
				if err := o.ReportRole(tenant, role); err != nil {
					return out, err
				}
			}
			for _, role := range report.Templates {
				if templates[role.ID] {
					continue
				}
				templates[role.ID] = true
				out.Templates++
				if err := o.ReportRole("", role); err != nil {
					return out, err
				}
			}
			if err := c.bootstrapWorkspaceAgents(ctx, s, tenant, o, &out); err != nil {
				return out, fmt.Errorf("initialize agents for workspace %s: %w", tenant, err)
			}
		}
		if o.Tenant != "" || len(tenants) < o.Batch {
			return out, nil
		}
	}
}

func (c *Console) bootstrapWorkspaceAgents(ctx context.Context, s AgentMigrationStore, tenant string, o AgentMigration, out *AgentMigrationResult) error {
	var after, owner string
	for {
		page, err := s.MigrationAgents(ctx, tenant, after, int32(o.AgentBatch))
		if err != nil || len(page) == 0 {
			return err
		}
		ids := make([]string, len(page))
		for i, row := range page {
			ids[i] = row.ID
		}
		configured, err := c.Enterprise.ConfiguredAgents(ctx, tenant, ids)
		if err != nil {
			return err
		}
		for _, row := range page {
			after = row.ID
			actor := row.Creator
			if actor == "" {
				if owner == "" {
					m, err := s.MigrationOwner(ctx, tenant)
					if err != nil {
						return fmt.Errorf("resolve workspace owner for agent %s: %w", row.ID, err)
					}
					owner = m.Actor
				}
				actor = owner
			}
			event := AgentAccessEvent{Agent: row, Target: commercial.AccessTarget{Kind: "agent", Resource: row.ID, Tenant: tenant, Actor: actor}}
			if configured[row.ID] {
				event.Skip = "already_initialized"
				out.Initialized++
			} else {
				if err := c.bootstrapAgentAccess(ctx, s, o, &event); err != nil {
					event.Failure = err
					return errors.Join(fmt.Errorf("agent %s: %w", row.ID, err), o.ReportAgent(event))
				}
				if event.Skip != "" {
					out.MissingScope++
				} else {
					out.Changed++
				}
			}
			if err := o.ReportAgent(event); err != nil {
				return err
			}
		}
		if len(page) < o.AgentBatch {
			return nil
		}
	}
}

func (c *Console) bootstrapAgentAccess(ctx context.Context, s MigrationMembers, o AgentMigration, event *AgentAccessEvent) error {
	t := event.Target
	v, err := c.legacyWhitelist(ctx, t)
	if err != nil {
		return err
	}
	if v.LegacyScope == "" {
		event.Skip = "missing_whitelist_scope"
		return nil
	}
	event.Previous = v
	if event.Agent.BackingApp != "" {
		app := t
		app.Kind, app.Resource = "app", event.Agent.BackingApp
		previous, err := c.legacyWhitelist(ctx, app)
		if err != nil {
			return err
		}
		if previous.LegacyScope == "specific" {
			if err := o.ReportAgent(AgentAccessEvent{Target: app, Agent: event.Agent, Previous: previous}); err != nil {
				return err
			}
		}
	}
	if !o.Apply {
		return nil
	}
	// A configured whitelist is the service's completion marker. Write it
	// last so a failed member or creator update remains eligible for retry.
	if _, err := c.migrateMemberPolicies(ctx, s, t, int32(o.MemberBatch)); err != nil {
		return err
	}
	if event.Agent.Creator != "" {
		if _, err := c.Enterprise.BindCreator(ctx, t); err != nil {
			return err
		}
	}
	automatic := true
	_, err = c.Enterprise.ResourceWhitelist(ctx, t, &automatic)
	return err
}
