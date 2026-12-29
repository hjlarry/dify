package domain

import (
	"context"
	"errors"
)

// AgentResources owns physical artifacts outside the database.
type AgentResources interface {
	AgentHomes
	Destroy(ctx context.Context, allocation AgentAllocation, workspace bool) error
}

type RetiredBinding struct{ ID, Ref string }
type RetiredResources struct {
	Tenant, Kind, ID, Token string
	Home, Workspace         string
	Bindings                []RetiredBinding
}

// The first participant destroys a retired workspace. Other participants
// release only their own binding. Attempt all even when an earlier call fails.
func (r RetiredResources) Release(ctx context.Context, backend AgentResources) error {
	if r.Home != "" {
		return backend.DeleteHome(ctx, r.Home)
	}
	var failed error
	for i, b := range r.Bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		a := AgentAllocation{BindingRef: b.Ref}
		if i == 0 {
			a.WorkspaceRef = r.Workspace
		}
		if err := backend.Destroy(ctx, a, a.WorkspaceRef != ""); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}
