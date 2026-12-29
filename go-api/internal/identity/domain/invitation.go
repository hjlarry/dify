package domain

import (
	"errors"
	"time"
)

var (
	ErrInvite           = Reject(400, "invalid_or_expired_token", "The token is invalid or has expired.")
	ErrAlreadyActivated = Reject(403, "already_activate", "Auth Token is invalid or account already activated, please check again.")
	ErrInviteAccount    = Reject(403, "invitation_account_mismatch", "This invitation was sent to another account. Please sign in with the invited account.")
	ErrInviteFull       = Reject(400, "workspace_member_limit_reached", "The workspace has reached its member limit, so this invitation cannot be accepted right now.")
	ErrCommitUncertain  = errors.New("membership commit outcome unknown")
)

type InviteLookup struct {
	Token       string `json:"token"`
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
}

type Invitation struct {
	AccountID                                   string `json:"account_id"`
	Email                                       string `json:"email"`
	WorkspaceID                                 string `json:"workspace_id"`
	Role                                        string `json:"role"`
	RequiresSetup                               *bool  `json:"requires_setup"`
	Source, Token, Claim, WorkspaceName, Status string `json:"-"`
	Joined, MembershipUsed                      bool   `json:"-"`
}

func (i Invitation) SetupRequired() bool {
	if i.RequiresSetup != nil {
		return *i.RequiresSetup
	}
	return i.Status == "pending"
}
func (i Invitation) MembershipRole() string {
	switch i.Role {
	case "admin", "editor", "dataset_operator":
		return i.Role
	}
	return "normal"
}

type Activation struct {
	InviteLookup
	Name     string `json:"name"`
	Language string `json:"interface_language"`
	Zone     string `json:"timezone"`
}

type PendingInvitation struct {
	AccountID string    `json:"-"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Expires   time.Time `json:"expires_at"`
}

var ErrPendingMissing = Reject(404, "pending_invitation_not_found", "No live invitation exists for this email in the workspace.")

type InviteAccount struct {
	ID, Email, Status, Language, Role string
}

var ErrAlreadyMember = Reject(400, "bad_request", "Account already in tenant.")

type PrepareInvitation struct {
	Email, Language string
	Account         InviteAccount
	RBAC            bool
}

type PreparedInvitation struct {
	Recipient          InviteAccount
	Inviter, Workspace string
}

var (
	ErrMemberLimit   = Reject(400, "limit_exceeded", "Unable to add member because the maximum workspace's member limit was exceeded")
	ErrMemberLicense = Reject(400, "limit_exceeded", "Workspace member license capacity reached.")
	ErrSeatLimit     = Reject(400, "limit_exceeded", "Unable to create account because the licensed seats limit was exceeded")
)
