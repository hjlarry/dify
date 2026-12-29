package domain

import (
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SpacePolicy maps product operations to the remote service's v2 contract.
// Only the operations consumed by retrieval and the Agent Stub are eligible.
type SpacePolicy struct {
	Operation, Action string
	Document          bool
}

func (a SpaceAccess) Policy() (SpacePolicy, error) {
	var p SpacePolicy
	if !a.Valid() || uuid.Validate(a.Tenant) != nil || uuid.Validate(a.App) != nil || uuid.Validate(a.User) != nil || uuid.Validate(a.Control) != nil {
		return p, ErrSpaceDenied
	}
	p.Operation = a.Operation
	switch a.Operation {
	case "getSettings":
		p.Operation, p.Action = "getKnowledgeSpaceProductSettings", "knowledge_spaces.settings.read"
	case "retrieveEvidence":
		p.Operation, p.Action = "runRetrievalTest", "queries.retrieval_test"
	case "listKnowledgeFs":
		p.Action = "knowledge_fs.ls"
	case "treeKnowledgeFs":
		p.Action = "knowledge_fs.tree"
	case "findKnowledgeFs":
		p.Action = "knowledge_fs.find"
	case "grepKnowledgeFs":
		p.Action = "knowledge_fs.grep"
	case "catKnowledgeFs":
		p.Action = "knowledge_fs.cat"
	case "statKnowledgeFs":
		p.Action = "knowledge_fs.stat"
	case "diffKnowledgeFs":
		p.Action = "knowledge_fs.diff"
	case "openNodeKnowledgeFs":
		p.Action = "knowledge_fs.open_node"
	case "getDocumentMultimodalManifest", "getDocumentMultimodalAsset":
		p.Action, p.Document = "documents.multimodal.read", true
	case "captureAgentKnowledgeInvestigation":
		p.Action = "queries.agent_investigation.capture"
	default:
		return p, ErrSpaceDenied
	}
	if p.Document && (!validResource(a.Resource) || utf8.RuneCountInString(a.Resource) > 255) || !p.Document && a.Resource != "" {
		return p, ErrSpaceDenied
	}
	return p, nil
}
func (p SpacePolicy) Query() bool {
	return p.Operation == "runRetrievalTest" || p.Operation == "captureAgentKnowledgeInvestigation"
}

type SpaceRevision struct {
	Space                             string
	Membership, ACL, External, Policy int64
}
type SpaceIssuance struct {
	Grant              SpaceGrant `json:"-"`
	ID, Subject, Hash  string
	Issued, Expires    time.Time
	Reservation, Audit []byte
}

type SignSpace func(SpaceRevision) (SpaceIssuance, error)
