package commercial

import "context"

// AccessTarget addresses either one resource or the workspace defaults for its kind.
// The actor is taken from the Console session, never from a target member.
type AccessTarget struct {
	Tenant, Actor, Kind, Resource, Language string
}
type PolicyAccount struct {
	ID     string `json:"account_id"`
	Name   string `json:"account_name"`
	Avatar string `json:"avatar"`
	Email  string `json:"email"`
}
type BindingState struct {
	ID     string `json:"binding_id"`
	Locked bool   `json:"is_locked"`
}
type MatrixAccount struct {
	PolicyAccount
	BindingState
}
type MatrixRole struct {
	ID   string `json:"role_id"`
	Name string `json:"role_name"`
	Tag  string `json:"role_tag"`
	BindingState
}
type PolicyAssignments struct {
	Policy   *AccessPolicy   `json:"policy"`
	Roles    []MatrixRole    `json:"roles"`
	Accounts []MatrixAccount `json:"accounts"`
}
type AccessMatrix struct {
	Items      []PolicyAssignments `json:"items"`
	Pagination *RBACPage           `json:"pagination"`
}
type PolicyBinding struct {
	ID       string `json:"id"`
	Tenant   string `json:"tenant_id"`
	Policy   string `json:"access_policy_id"`
	Kind     string `json:"resource_type"`
	Resource string `json:"resource_id"`
	Created  int64  `json:"created_at"`
}
type PolicyMemberBinding struct {
	PolicyBinding
	Account string `json:"account_id"`
	Name    string `json:"account_name"`
}
type PolicyRoleBinding struct {
	PolicyBinding
	Role string `json:"role_id"`
	Name string `json:"role_name"`
}
type PolicyMembers struct {
	Data []PolicyMemberBinding `json:"data"`
}
type PolicyRoles struct {
	Data []PolicyRoleBinding `json:"data"`
}
type BindingReplacement struct {
	Roles    []string `json:"role_ids"`
	Accounts []string `json:"account_ids"`
}

type PolicyBindings interface {
	AccessMatrix(ctx context.Context, target AccessTarget, q RoleQuery) (AccessMatrix, error)
	PolicyRoles(ctx context.Context, target AccessTarget, policy string) (PolicyRoles, error)
	PolicyMembers(ctx context.Context, target AccessTarget, policy string) (PolicyMembers, error)
	ReplaceWorkspaceBindings(ctx context.Context, target AccessTarget, policy string, v BindingReplacement) (PolicyAssignments, error)
	RemoveResourceMembers(ctx context.Context, target AccessTarget, policy string, accounts []string) error
	SetBindingLock(ctx context.Context, tenant string, actor string, id string, locked bool, lang string) (BindingState, error)
}

func (CommunityPorts) AccessMatrix(context.Context, AccessTarget, RoleQuery) (AccessMatrix, error) {
	return AccessMatrix{}, ErrRBACUnavailable
}
func (CommunityPorts) PolicyRoles(context.Context, AccessTarget, string) (PolicyRoles, error) {
	return PolicyRoles{}, ErrRBACUnavailable
}
func (CommunityPorts) PolicyMembers(context.Context, AccessTarget, string) (PolicyMembers, error) {
	return PolicyMembers{}, ErrRBACUnavailable
}
func (CommunityPorts) ReplaceWorkspaceBindings(context.Context, AccessTarget, string, BindingReplacement) (PolicyAssignments, error) {
	return PolicyAssignments{}, ErrRBACUnavailable
}
func (CommunityPorts) RemoveResourceMembers(context.Context, AccessTarget, string, []string) error {
	return ErrRBACUnavailable
}
func (CommunityPorts) SetBindingLock(context.Context, string, string, string, bool, string) (BindingState, error) {
	return BindingState{}, ErrRBACUnavailable
}
