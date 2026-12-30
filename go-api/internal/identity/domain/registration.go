package domain

import (
	"context"
	"time"
)

var (
	ErrEmailInUse           = Reject(400, "email_already_in_use", "A user with this email already exists.")
	ErrNormalizedEmailInUse = Reject(400, "normalized_email_already_in_use", "An account with an equivalent email address already exists.")
)

type Registration struct {
	Initialized                                               bool
	ID, Name, Email, Language, Zone, IP, Digest, Salt, Status string
	Workspace                                                 *OwnerWorkspace
}

type ProvisionedWorkspace struct {
	ID, Name, Plan, Status, PublicKey string
	Created, Updated                  time.Time
}

var ErrWorkspaceIDConflict = Reject(409, "conflict", "workspace ID already exists.")

type OwnerWorkspace struct {
	// For verified email sign-in, bind provisioning to the same address under the account lock.
	LoginEmail string
	ID, Name   string
	// Run under the account lock only when creating a new workspace.
	Prepare      func(context.Context) error
	BeforeCommit func(context.Context) error
}

var (
	ErrWorkspaceCreationDenied = Reject(400, "not_allowed_create_workspace", "Workspace not found, please contact system admin to invite you to join in a workspace.")
	ErrWorkspaceLimit          = Reject(400, "limit_exceeded", "Unable to create workspace because the maximum workspace limit was exceeded")
)

type WorkspaceActivation struct {
	ID           string `json:"workspace_id"`
	FirstCreated *int64 `json:"first_workspace_created_at"`
}
