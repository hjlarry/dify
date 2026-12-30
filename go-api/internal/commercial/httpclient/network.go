package httpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func networkError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errResponse) {
		return commercial.ErrNetworkResponse
	}
	var service *ServiceError
	if errors.As(err, &service) {
		switch service.Reason {
		case "VALIDATOR", "INVALID_ARGUMENT", "INVALID_NETWORK_ACCESS_INPUT":
			return commercial.ErrNetworkInput
		case "NETWORK_ACCESS_FORBIDDEN", "TENANT_ARCHIVED":
			return commercial.ErrNetworkForbidden
		case "NETWORK_ACCESS_NOT_ENTITLED":
			return commercial.ErrNetworkUnentitled
		case "NETWORK_ACCESS_GROUP_NOT_FOUND":
			return commercial.ErrNetworkMissing
		case "APP_NOT_FOUND":
			return commercial.ErrNetworkAppMissing
		case "NETWORK_ACCESS_VERSION_CONFLICT":
			return commercial.ErrNetworkConflict
		case "NETWORK_ACCESS_GROUP_NAME_CONFLICT":
			return commercial.ErrNetworkName
		case "NETWORK_ACCESS_GROUP_BOUND":
			return commercial.ErrNetworkBound
		case "INVALID_SECRET_KEY":
			return commercial.ErrBillingUnavailable
		}
	}
	return billingFailure(err)
}

func groupPath(t commercial.NetworkTarget) string {
	base := "/tenants/" + url.PathEscape(t.Tenant) + "/network-access-groups"
	if t.Group != "" {
		base += "/" + url.PathEscape(t.Group)
	}
	return base
}

func actorQuery(t commercial.NetworkTarget) url.Values {
	return url.Values{"actorAccountId": {t.Actor}}
}

type groupReply struct {
	ID          string      `json:"id"`
	Tenant      string      `json:"tenantId"`
	Name        *string     `json:"name"`
	Description *string     `json:"description"`
	CIDRs       []string    `json:"allowedCidrs"`
	Version     json.Number `json:"version"`
	Used        json.Number `json:"usedByCount"`
	Enforcing   json.Number `json:"enforcingCount"`
	Apps        []string    `json:"usedByAppIds"`
	UpdatedBy   *string     `json:"updatedByAccountId"`
	CreatedAt   time.Time   `json:"createdAt"`
	UpdatedAt   time.Time   `json:"updatedAt"`
}

func (r groupReply) group(t commercial.NetworkTarget) (commercial.NetworkGroup, error) {
	var empty commercial.NetworkGroup
	if r.ID == "" || r.Tenant != t.Tenant || t.Group != "" && r.ID != t.Group || r.Name == nil || r.Description == nil || r.UpdatedBy == nil || r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() || r.Apps == nil || len(r.CIDRs) < 1 || len(r.CIDRs) > 100 || !numbers(r.Version, r.Used, r.Enforcing) {
		return empty, commercial.ErrNetworkResponse
	}
	for _, app := range r.Apps {
		if app == "" {
			return empty, commercial.ErrNetworkResponse
		}
	}
	version, _ := r.Version.Int64()
	used, _ := r.Used.Int64()
	enforcing, _ := r.Enforcing.Int64()
	if version < 1 || used < 0 || enforcing < 0 || enforcing > used {
		return empty, commercial.ErrNetworkResponse
	}
	return commercial.NetworkGroup{ID: r.ID, Tenant: r.Tenant, Name: *r.Name, Description: *r.Description, CIDRs: r.CIDRs, Version: version, Used: used, Enforcing: enforcing, AppIDs: r.Apps, UpdatedBy: r.UpdatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, nil
}

func (c *billingClient) NetworkGroups(ctx context.Context, t commercial.NetworkTarget) (commercial.NetworkGroupList, error) {
	var out struct {
		Tenant   string       `json:"tenantId"`
		Entitled *bool        `json:"entitled"`
		Groups   []groupReply `json:"groups"`
	}
	var empty commercial.NetworkGroupList
	if err := c.network.request(ctx, "GET", groupPath(t), actorQuery(t), nil, nil, &out); err != nil {
		return empty, networkError(err)
	}
	if out.Tenant != t.Tenant || out.Entitled == nil || out.Groups == nil {
		return empty, commercial.ErrNetworkResponse
	}
	groups := make([]commercial.NetworkGroup, 0, len(out.Groups))
	for _, r := range out.Groups {
		g, err := r.group(t)
		if err != nil {
			return empty, err
		}
		groups = append(groups, g)
	}
	return commercial.NetworkGroupList{Tenant: t.Tenant, Entitled: *out.Entitled, Groups: groups}, nil
}

func (c *billingClient) readGroup(ctx context.Context, t commercial.NetworkTarget, method string, q url.Values, body any) (commercial.NetworkGroup, error) {
	var out struct {
		Group groupReply `json:"group"`
	}
	if err := c.network.request(ctx, method, groupPath(t), q, nil, body, &out); err != nil {
		return commercial.NetworkGroup{}, networkError(err)
	}
	return out.Group.group(t)
}
func (c *billingClient) NetworkGroup(ctx context.Context, t commercial.NetworkTarget) (commercial.NetworkGroup, error) {
	return c.readGroup(ctx, t, "GET", actorQuery(t), nil)
}
func (c *billingClient) SaveNetworkGroup(ctx context.Context, t commercial.NetworkTarget, v commercial.NetworkGroupEdit) (commercial.NetworkGroup, error) {
	body := map[string]any{"tenantId": t.Tenant, "actorAccountId": t.Actor, "name": v.Name, "description": v.Description, "mode": "", "allowedCidrs": v.CIDRs}
	method := "POST"
	if t.Group != "" {
		method = "PUT"
		body["groupId"] = t.Group
		body["expectedVersion"] = v.Version
	}
	return c.readGroup(ctx, t, method, nil, body)
}
func (c *billingClient) deleteNetwork(ctx context.Context, path string, q url.Values) (bool, error) {
	var out struct {
		Deleted *bool `json:"deleted"`
	}
	if err := c.network.request(ctx, "DELETE", path, q, nil, nil, &out); err != nil {
		return false, networkError(err)
	}
	if out.Deleted == nil {
		return false, commercial.ErrNetworkResponse
	}
	return *out.Deleted, nil
}
func (c *billingClient) DeleteNetworkGroup(ctx context.Context, t commercial.NetworkTarget, version int64) (bool, error) {
	q := actorQuery(t)
	q.Set("expectedVersion", strconv.FormatInt(version, 10))
	return c.deleteNetwork(ctx, groupPath(t), q)
}
