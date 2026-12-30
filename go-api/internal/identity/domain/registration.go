package domain

import "context"

var (
	ErrEmailInUse           = Reject(400, "email_already_in_use", "A user with this email already exists.")
	ErrNormalizedEmailInUse = Reject(400, "normalized_email_already_in_use", "An account with an equivalent email address already exists.")
)

type Registration struct {
	ID, Name, Email, Language, Zone, IP, Digest, Salt, Status string
	Workspace                                                 *OwnerWorkspace
}

type OwnerWorkspace struct {
	ID, Name string
	// Run under the account lock only when creating a new workspace.
	Prepare      func(context.Context) error
	BeforeCommit func(context.Context) error
}
