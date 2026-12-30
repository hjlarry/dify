package nodes

import (
	"context"
	"maps"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// NativeResources is produced by the host after resolving the snapshot's
// tools and datasets. A graph cannot supply protocol layers directly.
type NativeResources struct {
	Uploads                                            []string
	Grants                                             []engine.Fields `json:"-"`
	Warnings                                           []any
	Labels                                             map[string]string
	Icons                                              engine.Fields
	Shell, Config, Tools, Core, Knowledge, KnowledgeFS engine.Fields
	Delegation                                         *domain.AgentLayer
	Mention                                            func(kind, id string) string
}

type NativeRequest struct {
	Tracing                 *domain.ApplicationTrace
	Calls                   CallRuntime
	Child                   *domain.CallPermit
	saved                   engine.Fields
	Session                 domain.AgentSession
	Soul                    domain.AgentSoul
	Mode, InvokeFrom, Trace string
	Context                 NativeContext
	Resources               NativeResources
	Output                  engine.Fields
	ToolLimits              domain.AgentToolLimits
	Attempt                 int
}

func optionalAgentString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (r NativeRequest) Build(ctx context.Context, models ModelRuntime) (domain.AgentRunRequest, error) {
	s := r.Session
	scope := s.Scope
	o := scope.Owner
	if r.Attempt < 0 || o.Tenant == "" || o.User == "" || o.App == "" || o.Workflow == "" || s.Agent == "" || s.SnapshotID == "" || s.Binding == "" || s.BackendRef == "" || scope.Execution == "" || scope.Node == "" || o.Role != "account" && o.Role != "end-user" {
		return domain.AgentRunRequest{}, domain.ErrAgentRequest
	}
	mode := "workflow_run"
	switch r.InvokeFrom {
	case "debugger", "validation":
		mode = "single_step"
	case "service-api", "openapi", "web-app", "trigger", "explore", "published":
	default:
		return domain.AgentRunRequest{}, domain.ErrAgentRequest
	}
	model, vision, err := NativeModel(ctx, models, o.Tenant, r.Soul.Model)
	if err != nil {
		return domain.AgentRunRequest{}, err
	}
	user, err := r.Context.userLayer(ctx, models, vision)
	if err != nil {
		return domain.AgentRunRequest{}, err
	}
	identity := engine.Fields{"tenant_id": o.Tenant, "app_id": o.App, "workflow_id": o.Workflow, "workflow_run_id": optionalAgentString(o.Run), "node_id": scope.Node, "node_execution_id": scope.Execution, "agent_id": s.Agent}
	meta := maps.Clone(identity)
	meta["agent_config_snapshot_id"] = s.SnapshotID
	meta["binding_id"] = s.Binding
	if r.Mode == "" {
		r.Mode = "tell_agent_what_to_do"
	}
	meta["workflow_node_job_mode"] = r.Mode
	meta["runtime_support"] = r.Soul.Manifest()
	maps.Copy(identity, engine.Fields{"user_id": o.User, "user_from": o.Role, "conversation_id": optionalAgentString(o.Conversation), "agent_config_version_id": s.SnapshotID, "agent_config_version_kind": "snapshot", "agent_mode": mode, "invoke_from": r.InvokeFrom, "trace_id": optionalAgentString(r.Trace)})
	key := scope.Execution
	if o.Run != "" {
		key = o.Run + ":" + key
	}
	if r.Attempt > 0 {
		key += ":retry-" + strconv.Itoa(r.Attempt)
	}
	req := domain.AgentRunRequest{Composition: domain.AgentComposition{Version: 2}, Key: key, Snapshot: s.Snapshot, ToolLimits: r.ToolLimits, Metadata: meta}
	return r.compose(ctx, req, identity, model, vision, r.Context.Images, nativePrompt("workflow_node_job_prompt", "user", r.Context.Job), user)
}

func (r NativeRequest) compose(ctx context.Context, req domain.AgentRunRequest, identity engine.Fields, model domain.AgentLayer, vision bool, files []engine.File, prompts ...domain.AgentLayer) (domain.AgentRunRequest, error) {
	layers := &req.Composition.Layers
	add := func(name string, cfg engine.Fields) {
		*layers = append(*layers, domain.AgentLayer{Name: name, Config: cfg})
	}
	res := r.Resources
	if meta, ok := req.Metadata["runtime_support"].(engine.Fields); ok && len(res.Warnings) > 0 {
		list, _ := meta["unsupported_runtime_warnings"].([]any)
		meta["unsupported_runtime_warnings"] = append(list, res.Warnings...)
	}

	if r.Tracing != nil {
		identity["tracing"] = r.Tracing
	}
	add("execution_context", identity)
	var shell any
	if res.Shell != nil {
		shell = "shell"
		add("runtime", engine.Fields{"backend_binding_ref": r.Session.BackendRef})
		add("shell", res.Shell)
		if res.Config != nil {
			add("config", res.Config)
		}
	} else if res.Config != nil || res.KnowledgeFS != nil {
		return domain.AgentRunRequest{}, domain.ErrAgentRequest
	}
	if len(r.Soul.Tools.Dify) > 0 && res.Tools == nil && res.Core == nil ||
		len(r.Soul.Knowledge.Sets) > 0 && res.Knowledge == nil || len(r.Soul.Knowledge.Spaces) > 0 && res.KnowledgeFS == nil ||
		(len(r.Soul.Files) > 0 || len(r.Soul.Skills) > 0 || r.Soul.Note != "") && res.Config == nil ||
		(len(r.Soul.Calls) > 0 || r.Soul.Temporary) && res.Delegation == nil && r.Calls == nil {
		return domain.AgentRunRequest{}, domain.ErrAgentBinding
	}
	if (len(r.Soul.Calls) > 0 || r.Soul.Temporary) && res.Delegation == nil {
		var plan *domain.TemporaryPlan
		if r.Soul.Temporary {
			capture, err := r.Capture(identity, model, vision)
			if err != nil {
				return domain.AgentRunRequest{}, err
			}
			plan = &capture
		}
		launch, layer, names, err := r.Calls.LaunchCalls(ctx, r, plan, files)
		if err != nil {
			return domain.AgentRunRequest{}, err
		}
		req.Launch, res.Delegation = launch, &layer
		res.Mention = callMentions(res.Mention, names)
	}
	if soul := expandNativePrompt(r.Soul.Prompt.System, res.Mention); soul != "" {
		prompts = append([]domain.AgentLayer{nativePrompt("agent_soul_prompt", "prefix", soul)}, prompts...)
	}
	*layers = append(prompts, *layers...)
	add("history", nil)
	*layers = append(*layers, model)
	add("read_media", engine.Fields{"execution_context": "execution_context", "llm": "llm", "shell": shell})
	if res.Tools != nil {
		tools := maps.Clone(res.Tools)
		tools["shell"] = shell
		add("tools", tools)
	}
	if res.Core != nil {
		add("core_tools", res.Core)
	}
	if res.KnowledgeFS != nil {
		kb := maps.Clone(res.KnowledgeFS)
		kb["agent_supports_vision"] = vision
		add("knowledge_fs", kb)
	}
	if res.Knowledge != nil {
		add("knowledge", res.Knowledge)
	}
	if r.Output != nil {
		add("output", r.Output)
	}
	if res.Delegation != nil {
		*layers = append(*layers, *res.Delegation)
	}
	return req, nil
}
