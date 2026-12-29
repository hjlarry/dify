package domain

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var (
	ErrAgentVersion = identity.Reject(404, "not_found", "Agent config version not found.")
	ErrAgentChanged = identity.Reject(409, "conflict", "Agent config version changed. Please reload and try again.")
	ErrBuildSandbox = identity.Reject(404, "agent_build_sandbox_not_found", "The retained Build Sandbox is no longer available.")
)

// ReleaseSource is a detached read. The write must compare every field
// again after acquiring the Agent and shared draft locks.
type ReleaseSource struct {
	App, Agent, Version, Draft, Home, Config string
}

type BuildSource struct {
	App, Agent, Draft, Base, Home, Config, Binding, Workspace, Ref string
}

type BuildHome struct{ ID, Ref string }

var ErrApplyCommit = errors.New("unknown Build apply commit outcome")

// Apply the personal edit while preserving candidate management under
// the shared Composer. Mentions cannot cross a concurrent prompt edit.
func (b BuildSource) Apply(shared string) (string, error) {
	personal, err := StoredComposer(b.Config)
	if err != nil {
		return "", err
	}
	current, err := StoredComposer(shared)
	if err != nil {
		return "", err
	}
	if !slices.Equal(run.AgentMentionTokens(personal.Config.Prompt.System), run.AgentMentionTokens(current.Config.Prompt.System)) {
		return "", ErrAgentChanged
	}
	for _, key := range []string{"call_agents", "allow_temporary_agents"} {
		personal.Soul[key] = current.Soul[key]
	}
	raw, err := json.Marshal(personal.Soul)
	return string(raw), err
}

type NodeCopy struct {
	Source  string `json:"source_agent_id"`
	Version string `json:"source_snapshot_id"`
	Key     string `json:"idempotency_key"`
}

type RosterSource struct {
	Workflow, Binding, Kind, Agent, Version, Identity, Config string
}

var ErrAgentUnbound = identity.Reject(400, "agent_not_bound", "no agent is bound for this app/node")

type ConfigSelection struct {
	Node, Version string
	Build, Write  bool
}
type ConfigVersion struct{ Agent, ID, Kind string }

var ErrChecklistDraft = identity.Reject(404, "not_found", "No workflow draft found.")

type AgentEditor interface {
	WorkflowAgentConfigurations(context.Context, Scope) (map[string]AgentComposer, error)
	WorkflowCallChecklist(context.Context, Scope) (CallChecklist, error)
	SelectAgentConfig(context.Context, Scope, ConfigSelection) (ConfigVersion, error)
	PrepareNodeRoster(context.Context, Scope, string, AgentComposer, Filter) (RosterSource, error)
	SaveNodeRoster(context.Context, Scope, string, AgentComposer, Filter, RosterSource) (View, Scope, error)
	CopyRosterToNode(context.Context, Scope, string, NodeCopy) (View, error)
	SaveNodeJob(context.Context, Scope, string, AgentComposer, Filter) (View, error)
	SaveNodeVersion(context.Context, Scope, string, AgentComposer, Filter) (View, error)
	WorkflowComposer(ctx context.Context, sc Scope, node, snapshot string) (View, error)
	RequireComposerWorkflow(context.Context, Scope) error
	WorkflowAgentImpact(context.Context, Scope, string) (View, error)
	ComposerChoices(context.Context, Scope, string) (ComposerCandidates, error)
	AgentCallSource(context.Context, Scope, string) (CallSource, error)
	CallCandidatePage(context.Context, string, string, Filter) (View, error)
	CallObservations(context.Context, string, []string, bool) (map[string]CallObservation, error)
	PrepareBuildApply(context.Context, Scope) (BuildSource, error)
	ApplyBuild(context.Context, Scope, BuildSource, BuildHome) (AgentDraft, error)
	PrepareAgentRelease(context.Context, Scope) (ReleaseSource, error)
	PublishAgent(context.Context, Scope, ReleaseSource, *string) (View, error)
	AgentVersions(context.Context, Scope, string) (View, error)
	RestoreAgentVersion(context.Context, Scope, string) (View, error)
	CheckComposerApps(ctx context.Context, tenant string, ids []string) error
	ComposerDatasets(ctx context.Context, tenant string, ids []string) (map[string]View, error)
	AgentComposer(context.Context, Scope) (View, error)
	SaveComposer(context.Context, Scope, AgentComposer, Filter) (View, error)
	SaveBuild(context.Context, Scope, AgentComposer) (AgentDraft, error)
	BuildDraft(context.Context, Scope) (AgentDraft, error)
	CheckoutBuild(context.Context, Scope, bool) (AgentDraft, error)
	DiscardBuild(context.Context, Scope) error
	RefreshBuild(context.Context, Scope) (string, error)
}

type AgentDraft struct {
	Variant string          `json:"variant"`
	Summary json.RawMessage `json:"draft"`
	Soul    json.RawMessage `json:"agent_soul"`
}

var fileRefs = regexp.MustCompile(`dify-file-ref:[A-Za-z0-9_-]+={0,2}`)

// AddedAgentUploads validates only new structured references. An unchanged
// legacy attachment is allowed to survive edits to unrelated fields.
func AddedAgentUploads(before, after string) ([]string, error) {
	ids := map[string]bool{}
	var walk func(any, bool)
	walk = func(value any, newRef bool) {
		add := func(v any) {
			if id, ok := v.(string); ok && id != "" {
				ids[id] = newRef
			}
		}
		switch v := value.(type) {
		case []any:
			for _, child := range v {
				walk(child, newRef)
			}
		case map[string]any:
			if v["icon_type"] == "image" {
				add(v["icon"])
			}
			switch v["file_kind"] {
			case "upload_file":
				add(v["file_id"])
				return
			case "tool_file":
				return
			}
			switch v["transfer_method"] {
			case "tool_file":
				return
			case "local_file", "remote_url", "datasource_file":
				add(v["upload_file_id"])
				add(v["real_file_id"])
				if v["transfer_method"] == "datasource_file" {
					add(v["datasource_file_id"])
				}
				for _, k := range []string{"reference", "related_id"} {
					if ref, ok := v[k].(string); ok {
						add((engine.File{Reference: ref}).RelatedID())
					}
				}
			}
			for _, child := range v {
				walk(child, newRef)
			}
		case string:
			for _, ref := range fileRefs.FindAllString(v, -1) {
				if id := (engine.File{Reference: ref}).RelatedID(); id != ref {
					add(id)
				}
			}
		}
	}
	for i, src := range []string{after, before} {
		if src == "" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(src), &payload); err != nil || payload == nil {
			return nil, ErrInvalid
		}
		walk(payload, i == 0)
	}
	out := []string{}
	for id, added := range ids {
		if !added {
			continue
		}
		parsed, err := uuid.Parse(id)
		if err != nil {
			return nil, ErrInvalid
		}
		out = append(out, parsed.String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func MissingAgentFiles(files, owned []string) error {
	if len(files) == len(owned) {
		return nil
	}
	missing := slices.DeleteFunc(files, func(id string) bool { _, ok := slices.BinarySearch(owned, id); return ok })
	return identity.Reject(400, "invalid_param", "Upload files no longer exist: ['"+strings.Join(missing, "', '")+"']")
}

type AgentDebug struct {
	ConfigVersion
	App, Conversation string
}

var (
	ErrDebugConversation  = identity.Reject(404, "not_found", "Conversation Not Exists.")
	ErrPreviewUnavailable = identity.Reject(403, "agent_preview_unavailable", "Agent preview is not available in this edition.")
)
