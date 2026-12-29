package repo

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const (
	errRuntimeApp   domain.CallError = "native_runtime_app_unavailable"
	errChildApp     domain.CallError = "native_app_unavailable"
	errChildContext domain.CallError = "native_context_unavailable"
)

func (c lockedCall) liveChild(ctx context.Context, q *sqlc.Queries, create bool) (domain.CallRelease, error) {
	var empty domain.CallRelease
	w, err := c.work()
	if err != nil {
		return empty, err
	}
	if !w.SubmissionAllowed(time.Now()) || w.Record.Target.Kind != "dify" {
		return empty, domain.ErrCallInactive
	}
	g, err := q.LockChildAgent(ctx, sqlc.LockChildAgentParams{Tenant: c.parent.Tenant, Agent: w.Record.Target.ID})
	if err != nil {
		return empty, noRow(err, domain.ErrCallPin)
	}
	release, err := callRelease(ctx, q, c.parent, w.Record.Target, w.Record.Snapshot)
	if err != nil {
		return empty, err
	}
	if g.App == "" && create {
		if g.IconType == "image" && g.Icon != "" {
			if !domain.CallUUID(g.Icon) {
				return empty, errRuntimeApp
			}
			if _, err = q.AppIconOwned(ctx, sqlc.AppIconOwnedParams{Tenant: c.parent.Tenant, Icon: g.Icon}); err != nil {
				return empty, noRow(err, errRuntimeApp)
			}
		}
		release.App, err = q.CreateChildRuntimeApp(ctx, sqlc.CreateChildRuntimeAppParams{Tenant: c.parent.Tenant, Agent: release.Agent})
		if err != nil {
			return empty, noRow(err, errRuntimeApp)
		}
	} else {
		if g.App == "" || g.App != release.App {
			return empty, errChildApp
		}
		if _, err = q.LiveChildApp(ctx, sqlc.LiveChildAppParams{Tenant: c.parent.Tenant, App: g.App}); err != nil {
			return empty, noRow(err, errChildApp)
		}
	}
	return release, nil
}

// Give a published roster-only target an internal app before any remote
// allocation. Never repair a broken reference by replacing its identity.
func (s Runs) EnsureCallApp(ctx context.Context, d domain.CallPermit) (domain.CallRelease, error) {
	var release domain.CallRelease
	err := s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		release, err = c.liveChild(ctx, q, true)
		return err
	})
	if err != nil {
		return domain.CallRelease{}, err
	}
	return release, nil
}
