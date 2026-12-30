package domain

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const (
	ListRemoteSpaces  = "listKnowledgeSpaces"
	FreezeWorkspace   = "freezeDifyWorkspaceIntegration"
	ActivateWorkspace = "activateDifyWorkspaceIntegration"
	ProvisionSpace    = "provisionIntegratedKnowledgeSpace"
	DeleteRemoteSpace = "deleteIntegratedKnowledgeSpace"
	RevokeSpaceGrant  = "revokeCapabilityGrant"
)

// LifecycleScope is constructed from the cutover ledger or lifecycle outbox.
// Only delete and revoke bind to an existing remote knowledge space.
type LifecycleScope struct {
	Tenant, Control, Remote, Operation, Trace string
}

var ErrRemoteSpaceDeleted = errors.New("KnowledgeFS space already deleted")

type IssueLifecycle func(context.Context, LifecycleScope) (string, error)

var lifecycleDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (s LifecycleScope) Action() string {
	if uuid.Validate(s.Tenant) != nil || uuid.Validate(s.Control) != nil {
		return ""
	}
	if s.Operation == FreezeWorkspace || s.Operation == ActivateWorkspace {
		if !lifecycleDigest.MatchString(s.Trace) {
			return ""
		}
	} else if uuid.Validate(s.Trace) != nil {
		return ""
	}
	if s.Operation == DeleteRemoteSpace || s.Operation == RevokeSpaceGrant {
		if uuid.Validate(s.Remote) != nil {
			return ""
		}
	} else if s.Remote != "" {
		return ""
	}
	switch s.Operation {
	case ListRemoteSpaces:
		return "knowledge_spaces.list"
	case FreezeWorkspace:
		return "dify_integration.freeze"
	case ActivateWorkspace:
		return "dify_integration.activate"
	case ProvisionSpace:
		return "knowledge_spaces.provision"
	case DeleteRemoteSpace:
		return "knowledge_spaces.delete"
	case RevokeSpaceGrant:
		return "capability_grants.revoke"
	}
	return ""
}

type LifecycleBinding struct {
	Tenant, Control, OperationID, IdempotencyKey string
}

type ProvisionRequest struct {
	LifecycleBinding
	ProvisioningKey, Name, Slug string
	Icon, Description           *string
	Model, Profile              Object
}

type DeletionRequest struct {
	LifecycleBinding
	Remote, ProvisioningKey string
	Revision                int64
}
type DeletionProgress struct {
	Phase          string
	Revision       int64
	IrreversibleAt time.Time
}

type RevokeRequest struct {
	LifecycleBinding
	Remote, Grant, Event, Reason string
	Sequence                     int64
}

type RevokeAck struct {
	Applied  bool
	Sequence int64
	State    string
}
