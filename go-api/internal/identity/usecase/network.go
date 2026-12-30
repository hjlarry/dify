package usecase

import (
	"context"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type NetworkOperation int

const (
	NetworkRead NetworkOperation = iota
	NetworkGroupWrite
	NetworkAppWrite
	NetworkAppStatus
)

func (c *Console) CheckNetworkAccess(ctx context.Context, sc domain.ConsoleSubject, op NetworkOperation) error {
	write := op == NetworkGroupWrite || op == NetworkAppWrite
	if c.Config.RBACEnabled {
		scene := "ip_policy_view"
		if write {
			scene = "ip_policy_manage"
		}
		ok, err := c.Enterprise.CheckAccess(ctx, sc.ID, sc.AccountID, scene, "", "")
		if err != nil {
			return err
		}
		if !ok {
			return domain.Reject(403, "forbidden", "Access denied.")
		}
	} else {
		allowed := sc.Role == "owner" || sc.Role == "admin" || sc.Role == "editor" && op != NetworkGroupWrite || sc.Role == "normal" && op == NetworkAppStatus
		if !allowed {
			return domain.Reject(403, "network_access_role_denied", "Your workspace role does not allow this network access operation.")
		}
	}
	if write {
		paid, err := c.networkEntitlement(ctx, sc.ID, true)
		if err != nil {
			return err
		}
		if !paid {
			return domain.Reject(403, "paid_plan_required", "This feature requires a paid plan.")
		}
	}
	return nil
}

func (c *Console) networkEntitlement(ctx context.Context, tenant string, entitled bool) (bool, error) {
	if !entitled {
		return false, nil
	}
	info, err := c.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return false, domain.Reject(503, "service_unavailable", "Billing entitlement is temporarily unavailable.")
	}
	return info.Plan == "professional" || info.Plan == "team", nil
}

type NetworkGroupView struct {
	commercial.NetworkGroup
	Apps []domain.NetworkApp `json:"apps"`
}

func (c *Console) NetworkGroups(ctx context.Context, target commercial.NetworkTarget) ([]NetworkGroupView, bool, error) {
	list, err := c.SaaS.NetworkGroups(ctx, target)
	if err != nil {
		return nil, false, err
	}
	entitled, err := c.networkEntitlement(ctx, target.Tenant, list.Entitled)
	if err != nil {
		return nil, false, err
	}
	views := c.networkViews(ctx, target.Tenant, list.Groups)
	if !entitled {
		for i := range views {
			views[i].Enforcing = 0
		}
	}
	return views, entitled, nil
}

func (c *Console) NetworkGroup(ctx context.Context, target commercial.NetworkTarget, change *commercial.NetworkGroupEdit) (NetworkGroupView, error) {
	var group commercial.NetworkGroup
	var err error
	if change == nil {
		group, err = c.SaaS.NetworkGroup(ctx, target)
	} else {
		group, err = c.SaaS.SaveNetworkGroup(ctx, target, *change)
	}
	if err != nil {
		return NetworkGroupView{}, err
	}
	return c.networkViews(ctx, target.Tenant, []commercial.NetworkGroup{group})[0], nil
}

// Missing or unavailable display metadata must not change a policy's
// membership, usage counts or the order supplied by the control plane.
func (c *Console) networkViews(ctx context.Context, tenant string, groups []commercial.NetworkGroup) []NetworkGroupView {
	var apps map[string]domain.NetworkApp
	var ids []string
	for _, g := range groups {
		ids = append(ids, g.AppIDs...)
	}
	if len(ids) > 0 {
		var err error
		apps, err = c.Accounts.NetworkApps(ctx, tenant, ids)
		if err != nil {
			slog.WarnContext(ctx, "network policy app metadata unavailable", "workspace", tenant)
			apps = nil
		}
	}
	views := make([]NetworkGroupView, 0, len(groups))
	for _, g := range groups {
		v := NetworkGroupView{NetworkGroup: g, Apps: make([]domain.NetworkApp, 0, len(g.AppIDs))}
		for _, id := range g.AppIDs {
			if app, ok := apps[id]; ok {
				v.Apps = append(v.Apps, app)
			}
		}
		views = append(views, v)
	}
	return views
}
