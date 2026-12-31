package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type MigrationMembers interface {
	MigrationMembers(context.Context, string, domain.MemberTarget, int32) ([]domain.MemberTarget, error)
}

type MemberRoleMigration struct {
	Tenant                     string
	DBBatch, APIBatch, Workers int
	DryRun                     bool
	Preview                    func(member domain.MemberTarget, roleID string)
}

type RoleMigrationReport struct{ Tenants, Scanned, Migrated, Skipped int }

func (c *Console) MigrateMemberRoles(ctx context.Context, store MigrationMembers, o MemberRoleMigration) (out RoleMigrationReport, err error) {
	if o.DBBatch < 1 || o.DBBatch > 1<<31-1 || o.APIBatch < 1 || o.Workers < 1 {
		return out, errors.New("expected positive RBAC batch sizes and workers")
	}
	var after domain.MemberTarget
	var members []domain.MemberTarget
	// The owner can be the last membership in the workspace. Do not hold a
	// database cursor during network calls or split a tenant across owners.
	for {
		page, err := store.MigrationMembers(ctx, o.Tenant, after, int32(o.DBBatch))
		if err != nil {
			return out, err
		}
		for _, r := range page {
			if len(members) > 0 && r.Tenant != after.Tenant {
				if err = c.migrateWorkspaceRoles(ctx, members, o, &out); err != nil {
					return out, err
				}
				members = members[:0]
			}
			members = append(members, r)
			after = r
		}
		if len(page) < o.DBBatch {
			break
		}
	}
	if len(members) != 0 {
		err = c.migrateWorkspaceRoles(ctx, members, o, &out)
	}
	return out, err
}

func (c *Console) migrateWorkspaceRoles(ctx context.Context, members []domain.MemberTarget, o MemberRoleMigration, out *RoleMigrationReport) error {
	tenant := members[0].Tenant
	var owner string
	for _, r := range members {
		if r.Role == "owner" {
			owner = r.Member
		}
	}
	if owner == "" {
		return fmt.Errorf("workspace owner missing for %s", tenant)
	}
	ids, err := c.roleIDs(ctx, tenant, owner)
	if err != nil {
		return err
	}
	roles := []string{"owner", "admin", "editor", "normal"}
	if c.Config.DatasetOperators {
		roles = append(roles, "dataset_operator")
	}
	for _, role := range roles {
		if ids[role] == "" {
			return fmt.Errorf("missing builtin role %s for %s", role, tenant)
		}
	}
	for _, r := range members {
		if !slices.Contains(roles, r.Role) {
			return fmt.Errorf("unsupported legacy role %q in %s", r.Role, tenant)
		}
	}
	out.Tenants++
	for batch := range slices.Chunk(members, o.APIBatch) {
		if err := ctx.Err(); err != nil {
			return err
		}
		out.Scanned += len(batch)
		if o.DryRun {
			if o.Preview != nil {
				for _, r := range batch {
					o.Preview(r, ids[r.Role])
				}
			}
			continue
		}
		accounts := make([]string, len(batch))
		for i, r := range batch {
			accounts[i] = r.Member
		}
		current, err := c.Enterprise.BatchBoundRoles(ctx, tenant, owner, accounts)
		if err != nil {
			return err
		}
		group, work := errgroup.WithContext(ctx)
		group.SetLimit(min(o.Workers, len(batch)))
		var written atomic.Int64
		for _, r := range batch {
			if work.Err() != nil {
				break
			}
			role := ids[r.Role]
			if onlyRole(current[r.Member], role) {
				out.Skipped++
				continue
			}
			group.Go(func() error {
				if err := work.Err(); err != nil {
					return err
				}
				bound, err := c.Enterprise.ReplaceRoles(work, tenant, owner, r.Member, "", []string{role})
				if err != nil {
					return fmt.Errorf("replace member roles in %s for %s: %w", tenant, r.Member, err)
				}
				if bound.Account != r.Member || !onlyRole(bound.Roles, role) {
					return fmt.Errorf("unconfirmed member role for %s", r.Member)
				}
				written.Add(1)
				return nil
			})
		}
		err = group.Wait()
		if err == nil {
			err = ctx.Err()
		}
		out.Migrated += int(written.Load())
		if err != nil {
			return err
		}
	}
	return nil
}

func onlyRole(roles []commercial.RBACRole, id string) bool {
	return len(roles) > 0 && !slices.ContainsFunc(roles, func(r commercial.RBACRole) bool { return r.ID != id })
}
