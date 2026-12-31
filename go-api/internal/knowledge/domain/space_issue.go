package domain

import (
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

// SpacePolicy maps product operations to the remote service's v2 contract.
// Account-only MCP tools have a distinct, read-only set of operations.
type SpacePolicy struct {
	Operation, Action string
	ResourceType      string
	Permission        commercial.SpacePermission
	Document          bool
}

func (a SpaceAccess) Valid() bool {
	if a.Product {
		_, err := a.productPolicy()
		return err == nil
	}
	if a.Operation == "batchSpaceSummaries" {
		if !a.interactiveAccount() || a.OpenFiles || a.Resource != "" || len(a.Batch) < 1 || len(a.Batch) > 100 || a.Control != a.Batch[0] {
			return false
		}
		if a.Connection == "" {
			return len(a.Batch) == len(a.SummarySpaces) && uniqueSpaceIDs(a.Batch) && uniqueSpaceIDs(a.SummarySpaces)
		}
		if len(a.SummarySpaces) != 0 || !uniqueSpaceIDs(a.Batch) || !slices.IsSorted(a.Batch) {
			return false
		}
	} else if len(a.Batch) > 0 || len(a.SummarySpaces) > 0 {
		return false
	}
	if a.OpenFiles {
		if a.Connection != "" || a.Resource != "" {
			return false
		}
		for _, operation := range fileOperations {
			if operation == a.Operation {
				return a.interactiveAccount()
			}
		}
		return false
	} else if a.Connection == "" {
		return a.SpacePrincipal.Valid()
	}
	return a.interactiveAccount()
}
func uniqueSpaceIDs(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		pair, err := uuid.Parse(id)
		if err != nil || pair.String() != id || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (a SpaceAccess) interactiveAccount() bool {
	return a.Channel == "interactive" && a.Role == "account" && a.App == "" && a.SourceApp == "" && a.User != "" && a.Tenant != "" && (a.OpenFiles || len(a.SummarySpaces) > 0 || uuid.Validate(a.Connection) == nil)
}

func (a SpaceAccess) Policy() (SpacePolicy, error) {
	if a.Product {
		return a.productPolicy()
	}
	var p SpacePolicy
	if !a.Valid() || uuid.Validate(a.Tenant) != nil || a.Connection == "" && !a.OpenFiles && len(a.SummarySpaces) == 0 && uuid.Validate(a.App) != nil || uuid.Validate(a.User) != nil || uuid.Validate(a.Control) != nil {
		return p, ErrSpaceDenied
	}
	p.Operation = a.Operation
	switch a.Operation {
	case "retrieveEvidence":
		p.Operation, p.Action = "runRetrievalTest", "queries.retrieval_test"
	case "listKnowledgeFs":
		p.Action = "knowledge_fs.ls"
	case "grepKnowledgeFs":
		p.Action = "knowledge_fs.grep"
	case "catKnowledgeFs":
		p.Action = "knowledge_fs.cat"
	case "openNodeKnowledgeFs":
		p.Action = "knowledge_fs.open_node"
	default:
		if a.Connection != "" || len(a.SummarySpaces) > 0 {
			switch a.Operation {
			case "batchSpaceSummaries":
				p.Operation, p.Action = "batchKnowledgeSpaceProductSummaries", "knowledge_spaces.status.batch"
			case "listLogicalDocuments":
				p.Action = "logical_documents.list"
			case "getLogicalDocument":
				p.Action, p.Document = "logical_documents.read", true
			case "getDocumentOutline":
				p.Action, p.Document = "documents.outline.read", true
			case "listDocumentChunks":
				p.Action, p.Document = "documents.chunks.list", true
			case "getTidySettings", "getTidySummary", "listTidyFindings":
				p.Action = "knowledge_spaces.tidy.read"
			default:
				return p, ErrSpaceDenied
			}
		} else {
			switch a.Operation {
			case "getSettings":
				p.Operation, p.Action = "getKnowledgeSpaceProductSettings", "knowledge_spaces.settings.read"
			case "treeKnowledgeFs":
				p.Action = "knowledge_fs.tree"
			case "findKnowledgeFs":
				p.Action = "knowledge_fs.find"
			case "statKnowledgeFs":
				p.Action = "knowledge_fs.stat"
			case "diffKnowledgeFs":
				p.Action = "knowledge_fs.diff"
			case "getDocumentMultimodalManifest", "getDocumentMultimodalAsset":
				p.Action, p.Document = "documents.multimodal.read", true
			case WorkflowMissOperation:
				if a.Channel != "workflow" {
					return p, ErrSpaceDenied
				}
				p.Action = "queries.failed_retrieval.capture"
			case "captureAgentKnowledgeInvestigation":
				p.Action = "queries.agent_investigation.capture"
			default:
				return p, ErrSpaceDenied
			}
		}
	}
	if p.Document && (!validResource(a.Resource) || utf8.RuneCountInString(a.Resource) > 255) || !p.Document && a.Resource != "" {
		return p, ErrSpaceDenied
	}
	return p, nil
}
func (p SpacePolicy) Query() bool {
	return p.Permission == commercial.SpaceQuery || p.Operation == "createQualityReplay" || p.Operation == "matchGoldenQuestionEvidence" || p.Operation == "runRetrievalTest" || p.Operation == "captureAgentKnowledgeInvestigation" || p.Operation == WorkflowMissOperation
}

type SpaceRevision struct {
	Spaces                            []string
	Space                             string
	Revision                          int64
	Membership, ACL, External, Policy int64
}
type SpaceIssuance struct {
	Grant              SpaceGrant `json:"-"`
	ID, Subject, Hash  string
	Issued, Expires    time.Time
	Reservation, Audit []byte
}

type SignSpace func(SpaceRevision) (SpaceIssuance, error)
