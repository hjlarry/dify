package domain

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrImportStale  = identity.Reject(409, "draft_changed", "The draft changed after it was exported. Export it again and reapply your edits.")
	ErrNoDraft      = identity.Reject(404, "draft_workflow_not_exist", "Draft workflow need to be initialized.")
	ErrDraftStale   = identity.Reject(409, "draft_workflow_not_sync", "Workflow graph might have been modified, please refresh and resubmit.")
	ErrNoVersion    = identity.Reject(404, "not_found", "Workflow not found")
	ErrActive       = identity.Reject(400, "bad_request", "Cannot delete the active workflow version")
	ErrVersionTool  = identity.Reject(400, "bad_request", "Cannot delete workflow that is published as a tool")
	ErrDeleteDraft  = identity.Reject(400, "bad_request", "Cannot delete draft workflow versions")
	ErrRestoreDraft = identity.Reject(400, "bad_request", "source workflow must be published")
)

type Draft struct {
	ReplaceEnvironment bool            `json:"-"`
	Graph              json.RawMessage `json:"graph"`
	Features           json.RawMessage `json:"features"`
	Hash               *string         `json:"hash"`
	Force              bool            `json:"force"`
	GraphOnly          bool            `json:"_is_collaborative"`
	Patch              *PatchVariables `json:"environment_variable_patch"`
	Conversation       Variables       `json:"conversation_variables"`
}

type Mark struct {
	Name    *string `json:"marked_name"`
	Comment *string `json:"marked_comment"`
}

func (m Mark) Validate() error {
	if m.Name != nil && utf8.RuneCountInString(*m.Name) > 20 || m.Comment != nil && utf8.RuneCountInString(*m.Comment) > 100 {
		return ErrInvalid
	}
	return nil
}

type DraftVersion struct {
	ID      string
	Updated time.Time
}

type PublishPolicy struct {
	AgentTools   map[string][]AgentToolIssue
	CheckedDraft *DraftVersion
	MaxDepth     int
	Sandbox      bool
}
type Selection struct {
	Version, Creator string
	NamedOnly        bool
	Page, Limit      int
}

type Revision struct {
	ID            string          `json:"id"`
	Version       string          `json:"version"`
	Number        *int32          `json:"version_number"`
	Hash          string          `json:"hash"`
	Graph         json.RawMessage `json:"graph"`
	Features      json.RawMessage `json:"features"`
	Environment   Variables       `json:"environment_variables"`
	Conversation  Variables       `json:"conversation_variables"`
	Pipeline      []any           `json:"rag_pipeline_variables"`
	MarkedName    string          `json:"marked_name"`
	MarkedComment string          `json:"marked_comment"`
	CreatedBy     json.RawMessage `json:"created_by"`
	UpdatedBy     json.RawMessage `json:"updated_by"`
	Created       int64           `json:"created_at"`
	Updated       int64           `json:"updated_at"`
	ToolPublished bool            `json:"tool_published"`
}

type Change struct {
	Warning             *string
	ID, Hash, DraftHash string
	Created, Updated    int64
	Number              *int32
}

type DraftEdit struct {
	Features     json.RawMessage
	Conversation *Variables
	Environment  *PatchVariables
	Replace      bool
}

type ReleaseSnapshot struct {
	Version                    DraftVersion
	Mode                       string
	Draft, Published           *WorkflowDocument
	Tested, ServiceAPI, WebApp bool
}

type Workflows interface {
	ReleaseSnapshot(context.Context, Scope) (ReleaseSnapshot, error)
	DraftEnvironment(context.Context, Scope) (Variables, error)
	EditDraft(context.Context, Scope, DraftEdit) error
	DebugConversation(context.Context, Scope) ([]View, error)
	SaveDraft(context.Context, Scope, Draft) (Change, error)
	Publish(context.Context, Scope, Mark, PublishPolicy) (Change, error)
	Restore(context.Context, Scope, string) (Change, error)
	PublishedVersions(context.Context, Scope, Selection) ([]View, error)
	Revisions(context.Context, Scope, Selection) ([]Revision, error)
	MarkVersion(context.Context, Scope, string, Mark) error
	DeleteVersion(context.Context, Scope, string) error
}
