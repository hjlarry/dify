package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type quotaCreation struct {
	domain.Sessions
	locked bool
	syncs  []string
}

func (q *quotaCreation) WithWorkspaceQuota(ctx context.Context, create func(context.Context, func(context.Context) error) error) error {
	q.locked = true
	defer func() { q.locked = false }()
	return create(ctx, func(context.Context) error {
		if !q.locked {
			return domain.ErrUnavailable
		}
		return nil
	})
}

func (q *quotaCreation) QueueWorkspaceSync(_ context.Context, id string) error {
	if q.locked {
		panic("notification before quota release")
	}
	q.syncs = append(q.syncs, id)
	return nil
}

type creationLicense struct {
	roleGatewayProbe
	guard *quotaCreation
	info  fields
	reads int
}

func (l *creationLicense) SystemInfo(context.Context) (fields, error) {
	if !l.guard.locked {
		return nil, errors.New("license read outside quota guard")
	}
	l.reads++
	return l.info, nil
}

func TestWorkspaceCreationAdmission(t *testing.T) {
	ctx := t.Context()
	guard := &quotaCreation{}
	license := &creationLicense{guard: guard, info: fields{}}
	c := Console{Enterprise: license, Sessions: guard}
	create := func(ctx context.Context, in domain.OwnerWorkspace) error {
		if in.ID == "" || in.Name != "name" {
			t.Fatal(in.ID, in.Name)
		}
		if err := in.Prepare(ctx); err != nil {
			return err
		}
		return in.BeforeCommit(ctx)
	}
	run := func(want error) {
		t.Helper()
		if err := c.withOwnerWorkspace(ctx, "actor", "name", create); !errors.Is(err, want) || guard.locked {
			t.Fatalf("admission %v wanted %v", err, want)
		}
	}
	run(domain.ErrWorkspaceCreationDenied)
	c.Config.AllowCreateWorkspace = true
	run(nil)
	c.Config.EnterpriseEnabled = true
	c.Config.RBACEnabled = true
	license.info["IsAllowCreateWorkspace"] = false
	run(domain.ErrWorkspaceCreationDenied)
	license.info["IsAllowCreateWorkspace"] = true
	license.info["License"] = "broken"
	run(domain.ErrUnavailable)
	limits := fields{"enabled": true, "limit": float64(3), "used": float64(3)}
	license.info["License"] = fields{"workspaces": limits}
	run(domain.ErrWorkspaceLimit)
	if len(license.changes) > 0 {
		t.Fatal(license.changes)
	}
	limits["used"] = float64(2)
	run(nil)
	if !slices.Equal(license.changes, []string{"actor", "owner-id"}) || license.reads != 4 {
		t.Fatal(license.changes, license.reads)
	}
	// Activation that found an existing workspace consumes no license slot.
	if err := c.withOwnerWorkspace(ctx, "actor", "name", func(context.Context, domain.OwnerWorkspace) error { return nil }); err != nil || license.reads != 4 || len(license.changes) != 2 || len(guard.syncs) != 1 {
		t.Fatal(err)
	}
}
