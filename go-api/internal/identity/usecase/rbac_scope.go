package usecase

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type ScopeMigrationStore interface {
	MigrationMembers
	MigrationOwner(context.Context, string) (domain.MemberTarget, error)
	MigrationResources(context.Context, domain.AccessSync, int32) ([]domain.AccessSync, error)
}

type ScopeMigration struct {
	Tenant, Kind, Resource string
	Batch, MemberBatch     int
	Apply, ResumeMembers   bool
	Report                 func(commercial.AccessTarget, commercial.ResourceWhitelist) error
}
type ScopeMigrationResult struct{ Scanned, Matched, Changed, MemberBatches int }

func (c *Console) legacyWhitelist(ctx context.Context, t commercial.AccessTarget) (commercial.ResourceWhitelist, error) {
	v, err := c.Enterprise.ResourceWhitelist(ctx, t, nil)
	if err != nil {
		return v, err
	}
	switch v.LegacyScope {
	case "", "specific", "all", "only_me":
	default:
		return v, fmt.Errorf("unrecognized %s whitelist scope %q", t.Kind, v.LegacyScope)
	}
	slices.Sort(v.Accounts)
	v.Accounts = slices.Compact(v.Accounts)
	return v, nil
}

// RBAC locks system owner/admin grants. An account's legacy role can differ
// from the current bindings, so resolve the complete page before writing.
func (c *Console) migrateMemberPolicies(ctx context.Context, store MigrationMembers, t commercial.AccessTarget, batch int32) (int, error) {
	var after domain.MemberTarget
	count := 0
	for {
		page, err := store.MigrationMembers(ctx, t.Tenant, after, batch)
		if err != nil || len(page) == 0 {
			return count, err
		}
		ids := make([]string, len(page))
		for i, m := range page {
			ids[i] = m.Member
		}
		roles, err := c.Enterprise.BatchBoundRoles(ctx, t.Tenant, t.Actor, ids)
		if err != nil {
			return count, err
		}
		members := slices.DeleteFunc(ids, func(id string) bool {
			return slices.ContainsFunc(roles[id], func(role commercial.RBACRole) bool {
				return role.System() && (role.Tag == "owner" || role.Tag == "admin")
			})
		})
		if len(members) > 0 {
			if _, err := c.Enterprise.SaveUserPolicies(ctx, t, "", commercial.PolicyUserUpdate{Accounts: members, Policies: []string{"default"}}); err != nil {
				return count, err
			}
			count++
		}
		if len(page) < int(batch) {
			return count, nil
		}
		after = page[len(page)-1]
	}
}

func (c *Console) MigrateWhitelistScopes(ctx context.Context, s ScopeMigrationStore, o ScopeMigration) (out ScopeMigrationResult, err error) {
	kinds := []string{"app", "dataset"}
	if o.Kind != "all" {
		if !slices.Contains(kinds, o.Kind) {
			return out, errors.New("expected app, dataset or all")
		}
		kinds = []string{o.Kind}
	} else if o.Resource != "" {
		return out, errors.New("resource ID requires a specific resource type")
	}
	if o.Batch < 1 || o.Batch > math.MaxInt32 || o.MemberBatch < 1 || o.MemberBatch > math.MaxInt32 || o.Report == nil {
		return out, errors.New("expected positive batch sizes and a scope reporter")
	}
	if o.ResumeMembers && (!o.Apply || o.Tenant == "" || o.Resource == "") {
		return out, errors.New("member recovery requires --apply, --tenant-id, --resource-type and --resource-id")
	}
	for _, kind := range kinds {
		f := domain.AccessSync{Tenant: o.Tenant, Kind: kind, Resource: o.Resource}
		for {
			page, err := s.MigrationResources(ctx, f, int32(o.Batch))
			if err != nil {
				return out, err
			}
			for _, r := range page {
				f.After = r.Resource
				out.Scanned++
				if r.Actor == "" {
					owner, err := s.MigrationOwner(ctx, r.Tenant)
					if err != nil {
						return out, fmt.Errorf("owner for workspace %s: %w", r.Tenant, err)
					}
					r.Actor = owner.Actor
				}
				t := commercial.AccessTarget{Tenant: r.Tenant, Kind: kind, Actor: r.Actor, Resource: r.Resource}
				if err := c.migrateScope(ctx, s, t, o, &out); err != nil {
					return out, fmt.Errorf("migrate workspace %s %s %s: %w", t.Tenant, kind, t.Resource, err)
				}
			}
			if len(page) < o.Batch || f.Resource != "" {
				break
			}
		}
	}
	if o.ResumeMembers && out.Scanned == 0 {
		return out, errors.New("resource to recover not found")
	}
	return out, nil
}

func (c *Console) migrateScope(ctx context.Context, s MigrationMembers, t commercial.AccessTarget, o ScopeMigration, out *ScopeMigrationResult) error {
	current, err := c.legacyWhitelist(ctx, t)
	if err != nil {
		return err
	}
	if o.ResumeMembers {
		if !current.Automatic || current.LegacyScope != "all" {
			return errors.New("resource is not set for automatic inclusion")
		}
	} else if current.LegacyScope != "only_me" {
		return nil
	}
	out.Matched++
	if err := o.Report(t, current); err != nil {
		return err
	}
	if !o.Apply {
		return nil
	}
	if !o.ResumeMembers {
		automatic := true
		if _, err := c.Enterprise.ResourceWhitelist(ctx, t, &automatic); err != nil {
			return err
		}
		out.Changed++
	}
	batches, err := c.migrateMemberPolicies(ctx, s, t, int32(o.MemberBatch))
	out.MemberBatches += batches
	if err != nil {
		return fmt.Errorf("automatic inclusion enabled but member sync incomplete, retry with --resume-members: %w", err)
	}
	return nil
}
