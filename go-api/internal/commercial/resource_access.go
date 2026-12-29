package commercial

import "context"

type PolicyUser struct {
	Account  PolicyAccount  `json:"account"`
	Roles    []RBACRole     `json:"roles"`
	Policies []AccessPolicy `json:"access_policies"`
}
type PolicyUsers struct {
	Data       []PolicyUser `json:"data"`
	Pagination *RBACPage    `json:"pagination"`
}
type UserPolicies struct {
	Policies []AccessPolicy `json:"access_policies"`
}

// Nil means omitted. Dataset policy updates distinguish this from an explicit empty list.
type PolicyUserUpdate struct {
	Policies, Accounts []string
}
type ResourceWhitelist struct {
	Accounts  []string `json:"account_ids"`
	Automatic bool     `json:"automatic_include_workspace_members"`
}
type WhitelistEntry struct {
	Resource string
	Accounts []string
	Policy   string
}
type WhitelistConfig struct {
	Kind     string `json:"resource_type"`
	Resource string `json:"resource_id"`
	ResourceWhitelist
}
type WhitelistConfigs struct {
	Data []WhitelistConfig `json:"data"`
}

type ResourceAccess interface {
	PolicyUsers(ctx context.Context, target AccessTarget, q RoleQuery) (PolicyUsers, error)
	SaveUserPolicies(ctx context.Context, target AccessTarget, account string, v PolicyUserUpdate) (UserPolicies, error)
	ResourceWhitelist(ctx context.Context, target AccessTarget, automatic *bool) (ResourceWhitelist, error)
	WhitelistConfigs(ctx context.Context, tenant string, actor string, kind string, ids []string) (WhitelistConfigs, error)
	AppendWhitelist(ctx context.Context, tenant string, actor string, kind string, entries []WhitelistEntry) error
	BindCreator(ctx context.Context, target AccessTarget) error
}

func (CommunityPorts) PolicyUsers(context.Context, AccessTarget, RoleQuery) (PolicyUsers, error) {
	return PolicyUsers{}, ErrRBACUnavailable
}
func (CommunityPorts) SaveUserPolicies(context.Context, AccessTarget, string, PolicyUserUpdate) (UserPolicies, error) {
	return UserPolicies{}, ErrRBACUnavailable
}
func (CommunityPorts) ResourceWhitelist(context.Context, AccessTarget, *bool) (ResourceWhitelist, error) {
	return ResourceWhitelist{}, ErrRBACUnavailable
}
func (CommunityPorts) WhitelistConfigs(context.Context, string, string, string, []string) (WhitelistConfigs, error) {
	return WhitelistConfigs{}, ErrRBACUnavailable
}
func (CommunityPorts) AppendWhitelist(context.Context, string, string, string, []WhitelistEntry) error {
	return ErrRBACUnavailable
}
func (CommunityPorts) BindCreator(context.Context, AccessTarget) error { return ErrRBACUnavailable }
