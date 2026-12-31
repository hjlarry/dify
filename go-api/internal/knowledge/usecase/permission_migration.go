package usecase

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type LegacyDatasetReader interface {
	LegacyDatasetPermissions(context.Context, string, string, string, int32) ([]domain.LegacyDatasetAccess, error)
}

type PermissionMigration struct {
	Tenant, Dataset string
	Batch           int
	Apply           bool
	Preview         func(domain.LegacyDatasetAccess, bool) error
}
type PermissionMigrationResult struct {
	Scanned, Partial, Policies, Migrated int
}

// Whitelist and policy writes are independent. On a partial failure the operator
// can replay the affected dataset from its legacy state with --dataset-id.
func MigrateDatasetPermissions(ctx context.Context, db LegacyDatasetReader, port commercial.EnterprisePort, o PermissionMigration) (r PermissionMigrationResult, err error) {
	if o.Batch < 1 || o.Batch > math.MaxInt32 || o.Apply && port == nil || !o.Apply && o.Preview == nil {
		return r, errors.New("invalid dataset permission migration options")
	}
	after := ""
	for {
		page, err := db.LegacyDatasetPermissions(ctx, o.Tenant, o.Dataset, after, int32(o.Batch))
		if err != nil {
			return r, err
		}
		for _, d := range page {
			after = d.Dataset
			r.Scanned++
			automatic := false
			switch d.Permission {
			case "all_team_members":
				automatic = true
			case "partial_members":
				r.Partial++
			case "only_me":
			default:
				return r, fmt.Errorf("dataset %s has unsupported permission %q", d.Dataset, d.Permission)
			}
			if !o.Apply {
				if err := o.Preview(d, automatic); err != nil {
					return r, err
				}
				continue
			}
			target := commercial.AccessTarget{Tenant: d.Tenant, Actor: d.Actor, Kind: "dataset", Resource: d.Dataset}
			if _, err := port.ResourceWhitelist(ctx, target, &automatic); err != nil {
				return r, fmt.Errorf("replace dataset %s whitelist: %w", d.Dataset, err)
			}
			r.Migrated++
			if d.Permission == "partial_members" {
				for _, member := range d.Accounts {
					if _, err := port.SaveUserPolicies(ctx, target, member, commercial.PolicyUserUpdate{Policies: []string{"default"}}); err != nil {
						return r, fmt.Errorf("restore dataset %s account %s after whitelist replacement: %w", d.Dataset, member, err)
					}
					r.Policies++
				}
			}
		}
		if len(page) < o.Batch {
			return r, nil
		}
	}
}
