package spaceaccess

import (
	"context"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// SyncApp replaces one caller channel's published bindings inside the
// publication transaction. The app lock also serializes the first binding.
func SyncApp(ctx context.Context, q *sqlc.Queries, tenant, app, actor, channel string, spaces []string) error {
	if _, err := q.ShareSpaceWorkspace(ctx, tenant); err != nil {
		return err
	}
	if _, err := q.LockBindingApp(ctx, sqlc.LockBindingAppParams{Tenant: tenant, App: app, Channel: channel}); err != nil {
		return err
	}
	rows, err := q.LockAppSpaceBindings(ctx, sqlc.LockAppSpaceBindingsParams{Tenant: tenant, App: app, Channel: channel})
	if err != nil {
		return err
	}
	changes := make(map[string]string, len(spaces))
	for _, id := range spaces {
		control, err := uuid.Parse(id)
		if err != nil {
			return err
		}
		changes[control.String()] = "active"
	}
	for _, row := range rows {
		switch row.Status {
		case "active":
			if changes[row.Control] == "active" {
				delete(changes, row.Control)
			} else {
				changes[row.Control] = "revoked"
			}
		case "revoked":
			// Only a requested reactivation changes this binding.
		default:
			return ErrInconsistent
		}
	}
	// Different apps can reference the same spaces in a different order.
	for _, control := range slices.Sorted(maps.Keys(changes)) {
		space, err := q.AdvanceBindingEpoch(ctx, sqlc.AdvanceBindingEpochParams{Tenant: tenant, Control: control})
		if err != nil {
			return err
		}
		state := changes[control]
		n, err := q.SaveAppSpaceBinding(ctx, sqlc.SaveAppSpaceBindingParams{Tenant: tenant, App: app, Control: control, Channel: channel, Actor: actor, State: state})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrInconsistent
		}
		if state == "revoked" {
			if err := Queue(ctx, q, tenant, Space(space), channel, []string{"dify-app:" + app}, "app_binding_revoked"); err != nil {
				return err
			}
		}
	}
	return nil
}
