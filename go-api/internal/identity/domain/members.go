package domain

import "github.com/langgenius/dify/go-api/internal/commercial"

type MemberQuery struct {
	Keyword, Language string
	Operators         bool
	Page, Limit       int32
}

type MemberList struct {
	Accounts []Member `json:"accounts"`
	Total    *int     `json:"total,omitempty"`
	Pending  *int     `json:"pending_total,omitempty"`
}

type Member struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Email      string                  `json:"email"`
	Avatar     *string                 `json:"avatar"`
	AvatarURL  *string                 `json:"avatar_url"`
	LastLogin  *int64                  `json:"last_login_at"`
	LastActive *int64                  `json:"last_active_at"`
	Created    *int64                  `json:"created_at"`
	Role       string                  `json:"role"`
	Roles      []commercial.MemberRole `json:"roles"`
	Status     string                  `json:"status"`
}

var (
	ErrMemberInvalidRole  = Reject(400, "invalid_role", "Invalid role.")
	ErrMemberSelf         = Reject(400, "cannot_operate_self", "Cannot operate self.")
	ErrMemberMissing      = Reject(404, "member_not_found", "Member not in tenant.")
	ErrMemberRoleAssigned = Reject(400, "role_already_assigned", "The provided role is already assigned to the member.")
	ErrMemberDenied       = Reject(403, "forbidden", "No permission to update member.")
	ErrMembershipChanged  = Reject(409, "conflict", "Workspace membership changed during this operation.")
)

// Remember both join IDs. Leaving and rejoining a workspace invalidates
// in-flight changes even when the member was assigned the same role.
type MemberTarget struct {
	Tenant, Actor, ActorRole, ActorJoin string
	Member, Role, Join, Email, Status   string
}

func (m MemberTarget) CanChangeRole(role string, rbac bool) error {
	switch role {
	case "owner", "admin", "editor", "normal", "dataset_operator":
	default:
		return ErrMemberInvalidRole
	}
	if m.Actor == m.Member {
		return ErrMemberSelf
	}
	if m.Role == "owner" || (!rbac && m.ActorRole != "owner" && m.ActorRole != "admin") || role == "owner" && m.ActorRole != "owner" {
		return ErrMemberDenied
	}
	if m.Role == role {
		return ErrMemberRoleAssigned
	}
	return nil
}

var ErrMemberRemoveDenied = Reject(403, "forbidden", "No permission to remove member.")

func (m MemberTarget) CanRemove(rbac bool) error {
	if m.Actor == m.Member {
		return ErrMemberSelf
	}
	if m.Role == "owner" || (!rbac && m.ActorRole != "owner" && m.ActorRole != "admin") {
		return ErrMemberRemoveDenied
	}
	return nil
}

type InnerMember struct {
	Tenant, Account, Email, Role, Operator string
}

func (m InnerMember) ValidateRole() error {
	switch m.Role {
	case "admin", "editor", "normal", "dataset_operator":
		return nil
	case "owner":
		return Reject(400, "invalid_role", "cannot join workspace as owner.")
	default:
		return Reject(400, "invalid_role", "invalid workspace member role.")
	}
}
