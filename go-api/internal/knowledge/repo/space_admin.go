package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Serialize policy writes with membership changes and capability issuance.
// Read the local role after acquiring the workspace lock, so an account that
// lost authority while waiting cannot commit an outdated decision.
func (s *Store) administer(ctx context.Context, a domain.SpaceSubject, required commercial.SpacePermission, write bool, fn func(*sqlc.Queries, sqlc.AdministerSpaceRow) error) error {
	if uuid.Validate(a.Control) != nil {
		return domain.ErrProductSpace
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if write {
			if _, err := q.LockKnowledgeWorkspace(ctx, a.Tenant); err != nil {
				return missing(err, domain.ErrProductSpace)
			}
		} else {
			if _, err := q.ShareSpaceWorkspace(ctx, a.Tenant); err != nil {
				return missing(err, domain.ErrProductSpace)
			}
		}
		// Tag bindings can also be copied during a dataset upgrade before cutover.
		if required == commercial.SpaceConfigure || required == commercial.SpaceDelete {
			if _, err := q.ActiveSpaceCutover(ctx, a.Tenant); err != nil {
				return missing(err, domain.ErrProductOperation)
			}
		}
		row, err := q.AdministerSpace(ctx, sqlc.AdministerSpaceParams{Tenant: a.Tenant, Actor: a.Account, Control: a.Control})
		if err != nil {
			return missing(err, domain.ErrProductSpace)
		}
		if err = a.Authorize(row.LocalRole, required); err != nil {
			return err
		}
		return fn(q, row)
	})
}

func revocationSpace(row sqlc.AdministerSpaceRow) spaceaccess.Space {
	return spaceaccess.Space{ID: row.ID, Remote: row.Remote, KnowledgeSpaceRevision: row.KnowledgeSpaceRevision, ResourceVersion: row.ResourceVersion}
}

func advancePolicy(ctx context.Context, q *sqlc.Queries, a domain.SpaceSubject, acl, external int64) error {
	n, err := q.AdvanceSpacePolicy(ctx, sqlc.AdvanceSpacePolicyParams{Tenant: a.Tenant, Control: a.Control, AclDelta: acl, ExternalDelta: external})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrProductRequest
	}
	return nil
}

func (s *Store) SpacePolicy(ctx context.Context, a domain.SpaceSubject, change *domain.SpaceExternalChange) (domain.SpaceExternalAccess, error) {
	result := domain.SpaceExternalAccess{Personal: true}
	err := s.administer(ctx, a, commercial.SpaceConfigure, change != nil, func(q *sqlc.Queries, row sqlc.AdministerSpaceRow) error {
		p, err := q.SpaceExternalPolicy(ctx, sqlc.SpaceExternalPolicyParams{Tenant: a.Tenant, Control: a.Control})
		exists := err == nil
		if exists {
			result = domain.SpaceExternalAccess{SpaceChannels: domain.SpaceChannels{Service: p.ServiceApiEnabled, Agent: p.AgentEnabled, Workflow: p.WorkflowEnabled, MCP: p.McpEnabled}, Personal: p.PersonalAgentEnabled, Revision: p.Revision}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if change == nil {
			return nil
		}
		previous := result
		next, disabled := previous.Apply(*change)
		if next == previous && exists {
			return nil
		}
		actor := ""
		if next != previous {
			actor = a.Account
		}
		if err = q.SaveSpaceExternalPolicy(ctx, sqlc.SaveSpaceExternalPolicyParams{Tenant: a.Tenant, Control: a.Control, Service: next.Service, Agent: next.Agent, Workflow: next.Workflow, Mcp: next.MCP, Personal: next.Personal, Revision: next.Revision, Actor: actor}); err != nil {
			return err
		}
		if next.SpaceChannels != previous.SpaceChannels {
			if err = advancePolicy(ctx, q, a, 0, 1); err != nil {
				return err
			}
			for _, channel := range disabled {
				if err = spaceaccess.QueueDisabledChannel(ctx, q, a.Tenant, revocationSpace(row), channel); err != nil {
					return err
				}
			}
		}
		result = next
		return nil
	})
	if err != nil {
		return domain.SpaceExternalAccess{}, err
	}
	return result, nil
}

// A nil selection lists the existing records. An explicit empty list
// revokes all non-owner grants, retaining the history visible to managers.
func (s *Store) SpaceMembers(ctx context.Context, a domain.SpaceSubject, members []domain.SpaceMember) ([]domain.SpaceMember, error) {
	var result []domain.SpaceMember
	err := s.administer(ctx, a, commercial.SpaceConfigure, members != nil, func(q *sqlc.Queries, row sqlc.AdministerSpaceRow) error {
		params := sqlc.ListSpaceMembersParams{Tenant: a.Tenant, Control: a.Control}
		existing, err := q.ListSpaceMembers(ctx, params)
		if err != nil {
			return err
		}
		if members != nil {
			if err = replaceMembers(ctx, q, a, row, existing, members); err != nil {
				return err
			}
			existing, err = q.ListSpaceMembers(ctx, params)
			if err != nil {
				return err
			}
		}
		result = make([]domain.SpaceMember, len(existing))
		for i, m := range existing {
			result[i] = domain.SpaceMember{Account: m.Account, Role: m.Role, Status: m.Status, Revision: m.Revision}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func replaceMembers(ctx context.Context, q *sqlc.Queries, a domain.SpaceSubject, row sqlc.AdministerSpaceRow, existing []sqlc.ListSpaceMembersRow, members []domain.SpaceMember) error {
	if err := domain.ValidateMembers(row.Owner, members); err != nil {
		return err
	}
	ids := make([]string, len(members))
	roles := make(map[string]string, len(members))
	for i, m := range members {
		ids[i] = m.Account
		roles[m.Account] = m.Role
	}
	count, err := q.CheckSpaceMembers(ctx, sqlc.CheckSpaceMembersParams{Tenant: a.Tenant, Members: ids})
	if err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return domain.ErrProductRequest
	}
	if err = q.RevokeSpaceMembers(ctx, sqlc.RevokeSpaceMembersParams{Tenant: a.Tenant, Control: a.Control, Owner: row.Owner, Actor: a.Account, Members: ids}); err != nil {
		return err
	}
	data, err := json.Marshal(members)
	if err != nil {
		return err
	}
	if err = q.GrantSpaceMembers(ctx, sqlc.GrantSpaceMembersParams{Tenant: a.Tenant, Control: a.Control, Actor: a.Account, Members: data}); err != nil {
		return err
	}
	if err = advancePolicy(ctx, q, a, 1, 0); err != nil {
		return err
	}
	rank := map[string]int{"owner": 3, "editor": 2, "viewer": 1}
	var removed, narrowed []string
	for _, m := range existing {
		if m.Account == row.Owner || m.Status != "active" {
			continue
		}
		role := roles[m.Account]
		if role == "" {
			removed = append(removed, "dify-account:"+m.Account)
		} else if rank[role] < rank[m.Role] {
			narrowed = append(narrowed, "dify-account:"+m.Account)
		}
	}
	if len(removed) > 0 {
		if err = spaceaccess.Queue(ctx, q, a.Tenant, revocationSpace(row), "interactive", removed, "permission_revoked"); err != nil {
			return err
		}
	}
	if len(narrowed) > 0 {
		return spaceaccess.Queue(ctx, q, a.Tenant, revocationSpace(row), "interactive", narrowed, "permission_role_narrowed")
	}
	return nil
}

func (s *Store) LinkedAppCount(ctx context.Context, a domain.SpaceSubject, remote string) (int64, error) {
	var count int64
	err := s.administer(ctx, a, commercial.SpaceRead, false, func(q *sqlc.Queries, row sqlc.AdministerSpaceRow) error {
		if row.Remote != remote || row.State != "active" {
			return domain.ErrProductSpace
		}
		rows, err := q.LinkedSpaceApps(ctx, sqlc.LinkedSpaceAppsParams{Tenant: a.Tenant, Controls: []string{a.Control}})
		if err == nil && len(rows) > 0 {
			count = rows[0].Apps
		}
		return err
	})
	return count, err
}

// The exclusive workspace lock serializes manual changes with SyncApp,
// publication and grant issuance. Deleting an absent join must never create it.
func (s *Store) SpaceAppBindings(ctx context.Context, a domain.SpaceSubject, change *domain.SpaceAppBindingChange) ([]domain.SpaceAppBinding, error) {
	var out []domain.SpaceAppBinding
	err := s.administer(ctx, a, commercial.SpaceConfigure, change != nil, func(q *sqlc.Queries, row sqlc.AdministerSpaceRow) error {
		p := sqlc.SpaceAppBindingsParams{Tenant: a.Tenant, Control: a.Control}
		if change != nil {
			id, err := uuid.Parse(change.App)
			if err != nil || (change.Channel != "agent" && change.Channel != "workflow") {
				return domain.ErrProductRequest
			}
			p.App, p.Channel = id.String(), change.Channel
			if !change.Revoke {
				if _, err = q.EligibleSpaceBindingApp(ctx, sqlc.EligibleSpaceBindingAppParams{Tenant: a.Tenant, App: p.App, Channel: p.Channel}); err != nil {
					return missing(err, domain.ErrProductRequest)
				}
			}
		}
		rows, err := q.SpaceAppBindings(ctx, p)
		if err != nil {
			return err
		}
		if change != nil {
			state := "active"
			if change.Revoke {
				if len(rows) == 0 {
					return domain.ErrProductRequest
				}
				state = "revoked"
			}
			if len(rows) == 0 || rows[0].Status != state {
				if err = advancePolicy(ctx, q, a, 0, 1); err != nil {
					return err
				}
				n, err := q.SaveAppSpaceBinding(ctx, sqlc.SaveAppSpaceBindingParams{Tenant: a.Tenant, Control: a.Control, App: p.App, Channel: p.Channel, State: state, Actor: a.Account})
				if err != nil {
					return err
				}
				if n != 1 {
					return spaceaccess.ErrInconsistent
				}
				if change.Revoke {
					return spaceaccess.Queue(ctx, q, a.Tenant, revocationSpace(row), p.Channel, []string{"dify-app:" + p.App}, "app_binding_revoked")
				}
				rows, err = q.SpaceAppBindings(ctx, p)
				if err != nil {
					return err
				}
				if len(rows) != 1 {
					return spaceaccess.ErrInconsistent
				}
			}
		}
		out = make([]domain.SpaceAppBinding, len(rows))
		for i, b := range rows {
			out[i] = domain.SpaceAppBinding{ID: b.ID, App: b.AppID, Channel: b.JoinType, Status: b.Status, Revision: b.Revision}
		}
		return nil
	})
	return out, err
}
