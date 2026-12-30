package domain

import (
	"context"
	"errors"
	"regexp"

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
