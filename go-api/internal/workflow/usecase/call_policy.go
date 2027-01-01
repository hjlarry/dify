package usecase

import (
	"context"
	"errors"
	"slices"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type CallAccess interface {
	CallActor(context.Context, domain.CallParent, bool) (domain.CallActor, error)
	CallRelease(context.Context, domain.CallParent, domain.CallTarget, string) (domain.CallRelease, error)
}

type CallPolicy struct {
	Store           CallAccess
	Enterprise      commercial.EnterprisePort
	RBAC            bool
	ExternalEnabled bool
	// Historical is only for rechecking previously saved receipts. It
	// never grants the ability to submit a call or write a file.
	Historical bool
}

func (a CallPolicy) account(ctx context.Context, p domain.CallParent, member, kind, id, creator string) (bool, error) {
	if member == "" {
		return false, nil
	}
	if !a.RBAC {
		return member == "owner" || member == "admin" || member == "editor", nil
	}
	if creator == p.User {
		return true, nil
	}
	if a.Enterprise == nil {
		return false, domain.ErrCallPolicy
	}
	return a.Enterprise.CheckAccess(ctx, p.Tenant, p.User, kind+"_test_and_run", kind, id)
}

func (a CallPolicy) endUser(ctx context.Context, p domain.CallParent, v domain.CallActor) (bool, error) {
	switch v.Entry {
	case "service-api", "openapi":
		return v.API, nil
	case "trigger":
		return true, nil
	case "web-app":
		if !v.Site || a.Enterprise == nil {
			return false, nil
		}
		mode, err := a.Enterprise.WebAppAccessMode(ctx, v.RootApp)
		if err != nil {
			return false, err
		}
		switch mode {
		case "public":
			return true, nil
		case "private", "private_all":
			if v.Linked != "" {
				return a.Enterprise.CheckAppAccess(ctx, p.Tenant, v.RootApp, v.Linked, "account")
			}
		}
	}
	return false, nil
}

func (a CallPolicy) Parent(ctx context.Context, p domain.CallParent) (domain.CallActor, error) {
	v, err := a.Store.CallActor(ctx, p, a.Historical)
	if errors.Is(err, domain.ErrCallParentDenied) {
		return domain.CallActor{}, domain.ErrCallParentDenied
	}
	if err != nil {
		return domain.CallActor{}, domain.ErrCallPolicy
	}
	var ok bool
	switch {
	case p.Role == "end-user":
		ok, err = a.endUser(ctx, p, v)
	case p.Surface == "workflow":
		ok, err = a.account(ctx, p, v.Member, "app", p.App, v.Maintainer)
	default:
		ok, err = a.account(ctx, p, v.Member, "agent", p.Agent, v.Creator)
	}
	if err != nil {
		return domain.CallActor{}, domain.ErrCallPolicy
	}
	if !ok {
		return domain.CallActor{}, domain.ErrCallParentDenied
	}
	return v, nil
}

// Resolve applies the actor grant in addition to saved membership. Callers
// must repeat both checks for dispatch, even for pinned continuations.
func (a CallPolicy) Resolve(ctx context.Context, p domain.CallParent, v domain.CallActor, t domain.CallTarget, pin string) (domain.CallRelease, error) {
	var empty domain.CallRelease
	if !t.Roster() || t.Kind == "external" && !a.ExternalEnabled || t.ID == p.Agent || !slices.Contains(p.Config.Targets, t) {
		return empty, domain.ErrTargetForbidden
	}
	release, err := a.Store.CallRelease(ctx, p, t, pin)
	if p.Role == "account" {
		ok, err := a.account(ctx, p, v.Member, "agent", t.ID, release.Creator)
		if err != nil {
			return empty, domain.ErrCallPolicy
		}
		if !ok {
			return empty, domain.ErrTargetForbidden
		}
	}
	if errors.Is(err, domain.ErrCallUnavailable) {
		if pin != "" {
			return empty, domain.ErrPinUnavailable
		}
		return empty, domain.ErrTargetUnavailable
	}
	if err != nil {
		return empty, domain.ErrCallPolicy
	}
	return release, nil
}
