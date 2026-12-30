package commercial

import (
	"context"
	"errors"
	"time"
)

// NetworkPolicies is the Cloud control plane for workspace IP policies.
type NetworkPolicies interface {
	NetworkGroups(context.Context, NetworkTarget) (NetworkGroupList, error)
	NetworkGroup(context.Context, NetworkTarget) (NetworkGroup, error)
	SaveNetworkGroup(context.Context, NetworkTarget, NetworkGroupEdit) (NetworkGroup, error)
	DeleteNetworkGroup(context.Context, NetworkTarget, int64) (bool, error)
	NetworkBinding(context.Context, NetworkTarget) (NetworkAppPolicy, error)
	NetworkStatus(context.Context, NetworkTarget) (NetworkAppStatus, error)
	UpdateNetworkBinding(context.Context, NetworkTarget, NetworkBindingEdit) (NetworkAppPolicy, error)
	CleanupNetworkBinding(ctx context.Context, tenant, app string) (bool, error)
}

type NetworkTarget struct{ Tenant, Actor, Group, App string }
type NetworkGroupEdit struct {
	Name, Description string
	CIDRs             []string
	Version           int64
}

type NetworkGroup struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"tenant_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CIDRs       []string  `json:"allowed_cidrs"`
	Version     int64     `json:"version"`
	Used        int64     `json:"used_by_count"`
	Enforcing   int64     `json:"enforcing_count"`
	AppIDs      []string  `json:"app_ids"`
	UpdatedBy   *string   `json:"updated_by_account_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
type NetworkGroupList struct {
	Tenant   string
	Entitled bool
	Groups   []NetworkGroup
}
type NetworkBindingEdit struct {
	Enabled bool
	Group   *string
	Points  []string
	Version int64
}
type NetworkBinding struct {
	ID        string    `json:"id"`
	Tenant    string    `json:"tenant_id"`
	App       string    `json:"app_id"`
	Enabled   bool      `json:"enabled"`
	Group     *string   `json:"group_id"`
	Points    []string  `json:"access_points"`
	Version   int64     `json:"version"`
	UpdatedBy *string   `json:"updated_by_account_id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
type NetworkAppPolicy struct {
	Entitled, Effective bool
	Binding             *NetworkBinding
}
type NetworkAppStatus struct {
	Entitled, Configured, Enabled bool
	Points                        []string
}

var (
	ErrNetworkResponse   = errors.New("invalid network access group response")
	ErrNetworkInput      = errors.New("invalid network policy")
	ErrNetworkForbidden  = errors.New("network policy access forbidden")
	ErrNetworkUnentitled = errors.New("network policy not included")
	ErrNetworkMissing    = errors.New("network access group not found")
	ErrNetworkAppMissing = errors.New("network access app not found")
	ErrNetworkConflict   = errors.New("network access version conflict")
	ErrNetworkName       = errors.New("network access group name conflict")
	ErrNetworkBound      = errors.New("network access group still bound")
)

func (CommunityPorts) NetworkGroups(context.Context, NetworkTarget) (NetworkGroupList, error) {
	return NetworkGroupList{}, ErrNetworkUnentitled
}
func (CommunityPorts) NetworkGroup(context.Context, NetworkTarget) (NetworkGroup, error) {
	return NetworkGroup{}, ErrNetworkUnentitled
}
func (CommunityPorts) SaveNetworkGroup(context.Context, NetworkTarget, NetworkGroupEdit) (NetworkGroup, error) {
	return NetworkGroup{}, ErrNetworkUnentitled
}
func (CommunityPorts) DeleteNetworkGroup(context.Context, NetworkTarget, int64) (bool, error) {
	return false, ErrNetworkUnentitled
}
func (CommunityPorts) NetworkBinding(context.Context, NetworkTarget) (NetworkAppPolicy, error) {
	return NetworkAppPolicy{}, ErrNetworkUnentitled
}
func (CommunityPorts) NetworkStatus(context.Context, NetworkTarget) (NetworkAppStatus, error) {
	return NetworkAppStatus{}, ErrNetworkUnentitled
}
func (CommunityPorts) UpdateNetworkBinding(context.Context, NetworkTarget, NetworkBindingEdit) (NetworkAppPolicy, error) {
	return NetworkAppPolicy{}, ErrNetworkUnentitled
}
func (CommunityPorts) CleanupNetworkBinding(context.Context, string, string) (bool, error) {
	return false, ErrNetworkUnentitled
}
