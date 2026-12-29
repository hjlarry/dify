package commercial

import "context"

type AccessPolicy struct {
	ID          string   `json:"id"`
	Tenant      string   `json:"tenant_id"`
	Kind        string   `json:"resource_type"`
	Key         string   `json:"policy_key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permission_keys"`
	Builtin     bool     `json:"is_builtin"`
	Category    string   `json:"category"`
	Created     int64    `json:"created_at"`
	Updated     int64    `json:"updated_at"`
}

type PolicyList struct {
	Data       []AccessPolicy `json:"data"`
	Pagination *RBACPage      `json:"pagination"`
}

type PolicyMutation struct {
	Name        string   `json:"name"`
	Kind        string   `json:"resource_type,omitempty"`
	Description string   `json:"description"`
	Permissions []string `json:"permission_keys"`
}

type PolicyDirectory interface {
	AccessPolicies(ctx context.Context, tenant, actor, kind string, q RoleQuery) (PolicyList, error)
	AccessPolicy(ctx context.Context, tenant, actor, id, lang string) (AccessPolicy, error)
	SavePolicy(ctx context.Context, tenant, actor, id, lang string, v PolicyMutation) (AccessPolicy, error)
	DeletePolicy(ctx context.Context, tenant, actor, id, lang string) error
	CopyPolicy(ctx context.Context, tenant, actor, id, lang string) (AccessPolicy, error)
}

func (CommunityPorts) AccessPolicies(context.Context, string, string, string, RoleQuery) (PolicyList, error) {
	return PolicyList{}, ErrRBACUnavailable
}
func (CommunityPorts) AccessPolicy(context.Context, string, string, string, string) (AccessPolicy, error) {
	return AccessPolicy{}, ErrRBACUnavailable
}
func (CommunityPorts) SavePolicy(context.Context, string, string, string, string, PolicyMutation) (AccessPolicy, error) {
	return AccessPolicy{}, ErrRBACUnavailable
}
func (CommunityPorts) DeletePolicy(context.Context, string, string, string, string) error {
	return ErrRBACUnavailable
}
func (CommunityPorts) CopyPolicy(context.Context, string, string, string, string) (AccessPolicy, error) {
	return AccessPolicy{}, ErrRBACUnavailable
}
