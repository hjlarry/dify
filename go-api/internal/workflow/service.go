package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	models "github.com/langgenius/dify/go-api/internal/provider/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type Plugins interface {
	provider.Speech
	nodes.ModelClient
	nodes.StrategyClient
	usecase.ToolClient
}

type PersonalConnections interface {
	PrepareGuestRun(ctx context.Context, g connection.Guest, workflow, conversation string, required bool, input connection.RunInput) (*connection.Execution, error)
	ResolveGuestTool(ctx context.Context, e connection.Execution, graph, node, name string) (provider.ToolRequest, func(context.Context) error, error)
}

type Service struct {
	Personal                               PersonalConnections
	Metering                               metering.Scope
	AgentResources                         domain.AgentResources
	AgentInspector                         domain.AgentInspector
	ToolSandbox                            *adapter.Sandbox
	Telemetry                              *telemetry.Provider
	Enterprise                             *telemetry.Enterprise
	CallLimits                             usecase.CallLimits
	ExternalCalls                          usecase.ExternalCalls
	ExternalCallTotals                     func(context.Context, string, []string) (map[string]int64, error)
	AgentShellEnabled                      bool
	BuilderWorkers                         int
	ModerationLimits                       moderation.Limits
	Runs                                   repo.Runs
	Admission                              usecase.Admission
	Providers                              *models.Service
	Client                                 Plugins
	Knowledge                              *datasets.Service
	Cache                                  *engine.Cache
	Runtime                                nodes.Runtime
	Forms                                  *usecase.Forms
	MaxSteps, Parallelism, MaxVariableSize int
	MaxTime                                time.Duration
}

func (s *Service) Moderation(raw json.RawMessage, o domain.RunOwner) (moderation.Rule, error) {
	return moderation.Parse(raw, s.ModerationLimits, func(ctx context.Context, text string) (bool, error) {
		if s.Providers == nil {
			return false, moderation.ErrUnavailable
		}
		return s.Providers.Moderate(ctx, o.Tenant, o.User, o.App, text)
	})
}

func (s *Service) ChatModeration(features string, o domain.RunOwner) (moderation.Rule, error) {
	var config struct {
		Rule json.RawMessage `json:"sensitive_word_avoidance"`
	}
	if features != "" && json.Unmarshal([]byte(features), &config) != nil {
		return moderation.Rule{}, moderation.ErrUnavailable
	}
	return s.Moderation(config.Rule, o)
}

type Request struct {
	Connections                                       connection.RunInput
	FreshConversation                                 bool
	RejectUnreadInputs                                bool
	TriggerLog, TriggerReservation, ExpectedGraph     string
	Target                                            domain.Target
	Origin, Session, Entry, Trigger                   string
	Inputs                                            engine.Fields
	Files                                             []engine.Fields
	Conversation, Message, Query, Trace, TraceSession string
	Round                                             int
	Run, Task                                         string
}

// Admission and worker preparation must agree. A personal connection can
// never be resolved by silently substituting workspace credentials.
func checkRunAccess(origin, graph string) error {
	switch origin {
	case "service-api", "openapi":
		return identity.CheckServiceGraph(graph)
	case "web-app":
		if err := identity.CheckServiceGraph(graph); err != nil {
			return identity.ErrAppBroken
		}
	}
	return nil
}

func (s *Service) compile(v domain.Version, entry string) (*engine.Plan, error) {
	if s.Cache == nil {
		return Compiler().Compile([]byte(v.Graph), entry)
	}
	return s.Cache.Compile(engine.PlanKey{Tenant: v.Tenant, App: v.App, Workflow: v.ID, Revision: v.Version, Entry: entry}, []byte(v.Graph))
}

func (s *Service) files(j domain.Job) *adapter.Files {
	f := &adapter.Files{Job: j, Writer: s.Runs}
	if s.Knowledge != nil {
		f.Storage = s.Knowledge.Files
	}
	return f
}

func (s *Service) decrypt(ctx context.Context, tenant, ciphertext string) (string, error) {
	raw, err := json.Marshal(provider.Credentials{"value": ciphertext})
	if err != nil {
		return "", err
	}
	plain, err := s.Providers.Vault.Decrypt(ctx, tenant, string(raw), []string{"value"})
	if err != nil {
		return "", err
	}
	value, ok := plain["value"].(string)
	if !ok {
		return "", ErrVariables
	}
	return value, nil
}

func (s *Service) Submit(ctx context.Context, r Request) (domain.Execution, error) {
	e, err := s.Build(ctx, r)
	if err != nil {
		return domain.Execution{}, err
	}
	if err = s.Admission.Schedule(ctx, e); err != nil {
		return domain.Execution{}, err
	}
	return e, nil
}

// Build freezes the source and typed caller inputs before quota admission.
// Graph and actor selection are made by an authenticated host, never by
// unmarshalling an Execution or an Owner from the request body.
func (s *Service) Build(ctx context.Context, r Request) (domain.Execution, error) {
	var invalid domain.Execution
	t := r.Target
	if r.Origin == "web-app" || r.Origin == "explore" {
		t.Workflow = ""
	}
	if t.Workflow != "" && r.Origin != "trigger" {
		if err := s.Admission.CheckPinned(ctx, t.Tenant); err != nil {
			return invalid, err
		}
	}
	v, err := s.Runs.Definition(ctx, t)
	if err != nil {
		return invalid, err
	}
	if r.ExpectedGraph != "" && r.ExpectedGraph != v.Graph {
		return invalid, domain.ErrRunConflict
	}
	if r.Run == "" {
		r.Run = uuid.NewString()
	}
	if r.Task == "" {
		r.Task = uuid.NewString()
	}
	o := domain.RunOwner{Tenant: t.Tenant, App: t.App, Workflow: v.ID, Run: r.Run, Role: t.Role, User: t.User, Mode: v.Mode, Conversation: r.Conversation}
	if o.Role == "account" {
		r.Session = o.User
	}
	if r.Trigger == "" {
		r.Trigger = "app-run"
		if t.Draft {
			r.Trigger = "debugging"
		}
	}
	e := domain.Execution{TraceParent: telemetry.TraceParent(ctx), Owner: o, TriggerLog: r.TriggerLog, TriggerReservation: r.TriggerReservation, Task: r.Task, Origin: r.Origin, Trigger: r.Trigger, Session: r.Session, Entry: r.Entry, Message: r.Message, Definition: v, Query: r.Query, Round: r.Round, Trace: r.Trace, TraceSession: r.TraceSession}
	if !o.Valid() || t.Draft != (e.Origin == "debugger") || e.Entry != "" && (r.Origin != "trigger" && r.Origin != "debugger") {
		return invalid, domain.ErrNoWorkflow
	}
	if err = s.authorizeTools(ctx, r, &e); err != nil {
		return invalid, err
	}
	if t.Draft {
		if err = s.requireTestCredentials(ctx, t.Principal, v.Graph, ""); err != nil {
			return invalid, err
		}
	}
	plan, err := s.compile(v, r.Entry)
	if err != nil {
		return invalid, err
	}
	root, ok := plan.Node(plan.RootID())
	if !ok {
		return invalid, domain.ErrNoWorkflow
	}
	if e.Origin == "trigger" && (root.Type != "trigger-"+e.Trigger || root.ID != e.Entry) {
		return invalid, domain.ErrTriggerEntry
	}
	f := s.files(domain.Job{Execution: e})
	resolve := func(ctx context.Context, ref engine.Fields, author bool) (engine.File, error) {
		file, err := f.Resolve(ctx, ref, author)
		if err == nil && author && file.Reference != "" && file.TransferMethod != "tool_file" {
			e.DefaultUploads = append(e.DefaultUploads, file.RelatedID())
		}
		return file, err
	}
	files, err := nodes.SystemFiles(ctx, v.Features, r.Files, resolve)
	if err != nil {
		return invalid, inputError(err)
	}
	var args nodes.InputValues
	switch {
	case root.Type == "start":
		args, err = nodes.PrepareInputs(ctx, root, r.Inputs, resolve)
	case strings.HasPrefix(root.Type, "trigger-") && (e.Origin == "trigger" || e.Origin == "debugger"):
		args.Inputs = r.Inputs
	case strings.HasPrefix(root.Type, "trigger-"):
		return invalid, domain.ErrTriggerEntry
	default:
		return invalid, domain.ErrNoWorkflow
	}
	if err != nil {
		return invalid, inputError(err)
	}
	sys := engine.Fields{"user_id": e.Session, "app_id": o.App, "workflow_id": o.Workflow, "workflow_run_id": o.Run, "files": files}
	if o.Mode == "advanced-chat" {
		sys["query"], sys["conversation_id"], sys["dialogue_count"] = e.Query, o.Conversation, e.Round
	} else {
		sys["timestamp"] = time.Now().Unix()
	}
	bootstrap, err := NewRunPool(ctx, plan, Bootstrap{System: sys, Inputs: args.Inputs, InputOrder: args.Order}, nil)
	if err != nil {
		return invalid, err
	}
	e.InputOrder = args.Order
	e.Arguments, err = bootstrap.Snapshot()
	if err != nil {
		return invalid, err
	}
	e.Inputs, err = usecase.RunInputs(bootstrap, root.ID)
	if err != nil {
		return invalid, err
	}
	if !e.Valid() {
		return invalid, domain.ErrRunConflict
	}
	tools, err := LoadWorkflowTools(ctx, o.Tenant, plan, s.Cache, s.Providers.Store.WorkflowTool)
	if err != nil {
		return invalid, err
	}
	e.Tools = tools.Bindings()
	return e, nil
}

func inputError(err error) error {
	var reject *identity.Rejection
	if errors.As(err, &reject) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return identity.Reject(400, "invalid_param", err.Error())
}

func (s *Service) FormService() *usecase.Forms {
	if s.Forms != nil {
		return s.Forms
	}
	if s.Providers == nil || s.Knowledge == nil || s.Knowledge.Files.Objects == nil {
		return nil
	}
	return &usecase.Forms{Store: s.Runs, Objects: s.Knowledge.Files.Objects, Vault: s.Providers.Vault}
}

func (s *Service) Worker() usecase.Worker {
	return usecase.Worker{Enterprise: s.Enterprise, Telemetry: s.Telemetry, Store: s.Runs, Admission: s.Admission, Vault: s.Providers.Vault, Prepare: s.Prepare, Forms: s.FormService()}
}

// Prepare also runs on an independent worker. The job pins its own root
// graph and each nested publication. Fresh credentials are bound at use.
func (s *Service) Prepare(ctx context.Context, j domain.Job) (usecase.Program, error) {
	var prog usecase.Program
	if !j.Valid() {
		return prog, domain.ErrRunConflict
	}
	o, v := j.Owner, j.Definition
	if j.Connections != nil {
		if s.Personal == nil || !guestRunMatchesGraph(j.Execution) {
			return prog, domain.ErrRunConflict
		}
		if err := s.Runs.ValidateGuestRun(ctx, j.Execution); err != nil {
			return prog, err
		}
	} else if err := checkRunAccess(j.Origin, v.Graph); err != nil {
		return prog, err
	}
	var plan *engine.Plan
	var err error
	if j.DebugContainer {
		plan, err = Compiler().CompileNode([]byte(v.Graph), j.Entry)
		if err == nil {
			node, _ := plan.Node(j.Entry)
			if node.Type != "iteration" && node.Type != "loop" {
				return prog, domain.ErrRunConflict
			}
		}
	} else {
		plan, err = s.compile(v, j.Entry)
	}
	if err != nil {
		return prog, err
	}
	pinned := repo.PinnedSources{Pool: s.Runs.Pool, Bindings: j.Tools}
	tools, err := LoadWorkflowTools(ctx, o.Tenant, plan, s.Cache, pinned.Lookup)
	if err != nil {
		return prog, err
	}
	files := s.files(j)
	prog = s.program(j, plan, tools, files)
	if o.Mode == "advanced-chat" && j.Message != "" {
		prog.Moderation, err = s.ChatModeration(v.Features, o)
		if err != nil {
			return prog, err
		}
	}
	if j.PauseID != "" || len(j.Checkpoint) > 0 {
		s.restorePublications(files, o)
		return prog, nil
	}
	if j.DebugContainer {
		prog.Variables, err = usecase.OpenDebugPool(ctx, s.Providers.Vault, j, files.URL)
		return prog, err
	}
	args, err := engine.RestoreInputs(ctx, j.Arguments, files.URL)
	if err != nil {
		return prog, err
	}
	sys := args.ByPrefix("sys")
	if sys["app_id"] != o.App || sys["workflow_id"] != o.Workflow || sys["workflow_run_id"] != o.Run || sys["user_id"] != j.Session || o.Conversation != "" && sys["conversation_id"] != o.Conversation {
		return prog, domain.ErrRunConflict
	}
	conversation, err := s.Runs.Conversation(ctx, j)
	if err != nil {
		return prog, err
	}
	prog.Variables, err = NewRunPool(ctx, plan, Bootstrap{Tenant: o.Tenant, System: sys, Inputs: args.ByPrefix(plan.RootID()), InputOrder: j.InputOrder, Environment: v.Environment, Conversation: conversation, MaxVariableSize: s.MaxVariableSize}, s.decrypt)
	return prog, err
}

func (s *Service) SubmitForm(ctx context.Context, p domain.Principal, origin, token, action string, data engine.Fields) error {
	_, err := s.AcceptForm(ctx, p, origin, token, action, data)
	return err
}

func (s *Service) AcceptForm(ctx context.Context, p domain.Principal, origin, token, action string, data engine.Fields) (domain.FormRecord, error) {
	forms := s.FormService()
	if forms == nil {
		return domain.FormRecord{}, domain.ErrNoForm
	}
	return forms.Submit(ctx, p, origin, token, action, data, func(actor domain.Principal) nodes.InputFileResolver {
		owner := domain.RunOwner{Tenant: actor.Tenant, App: actor.App, User: actor.User, Role: actor.Role}
		return s.files(domain.Job{Execution: domain.Execution{Owner: owner, Origin: origin}}).Resolve
	})
}

// program binds host capabilities after selecting the immutable plan. Workers
// and synchronous debug runs use the same executors, limits and file policy.
func (s *Service) program(j domain.Job, plan *engine.Plan, tools *WorkflowTools, files *adapter.Files) usecase.Program {
	var prog usecase.Program
	o := j.Owner
	prog.Plan, prog.Sources = plan, tools.GraphonSource
	if forms := s.FormService(); forms != nil {
		prog.Forms = forms.Bind(j)
	}
	var runtime func(domain.RunOwner, *engine.Plan) nodes.Runtime
	runtime = func(owner domain.RunOwner, current *engine.Plan) nodes.Runtime {
		rt := s.Runtime
		if prog.Forms != nil {
			rt.Forms = prog.Forms.Resolve
		}
		rt.Owner, rt.Files, rt.Strategy = owner, files, s.Client
		rt.Native.InvokeFrom, rt.Native.Trace = j.Origin, j.Trace
		rt.Native.Tracing, rt.Native.TraceSession = s.Admission.Tracing, j.TraceSession
		_, rt.Native.Standalone = files.Writer.(*repo.DebugStep)
		if owner.App != o.App {
			rt.Native.External = nil
		}
		if rt.Native.Backend != nil {
			e := j.Execution
			e.Owner = owner
			s.bindAgentResources(&rt.Native, e, s.agentTools(e, files))
			if rt.Native.OutputFiles == nil {
				rt.Native.OutputFiles = s.nativeOutputs(files, rt.Native.File)
			}
		}
		rt.TriggerFile = func(ctx context.Context, ref engine.Fields) (engine.File, error) {
			return files.Resolve(ctx, ref, false)
		}
		rt.Models.Resolve, rt.Models.Client = usecase.BindModel(owner, s.Providers), s.Client
		if owner.Conversation != "" && j.Message != "" && owner == o {
			rt.Models.History = func(ctx context.Context, _ provider.Model, limit int) ([]nodes.Turn, error) {
				return s.History(ctx, owner, j.Message, limit, files.Resolve)
			}
		}
		bindings := adapter.ToolProviders{MCPIdentity: s.mcpIdentity, RenewMCP: s.Providers.RenewMCP, Sandbox: s.ToolSandbox, Resolver: s.Providers, Models: s.Client, Speech: s.Client, Builtin: usecase.BuiltinTools{Owner: owner, Message: j.Message, Resolver: s.Providers, Client: s.Client, Source: s.toolSource(j, owner, current, tools)}, Store: s.Providers.Store, Vault: s.Providers.Vault, Files: files}
		rt.Tools.Resolve, rt.Tools.ResolveFile = bindings.Resolve, rt.TriggerFile
		rt.Tools.Workflow = WorkflowCalls{Owner: owner, Tools: tools, Decrypt: s.decrypt, ResolveFile: files.Resolve,
			Registry: func(child domain.RunOwner, p *engine.Plan) engine.Registry { return runtime(child, p).Registry() },
		}.Resolve
		if s.Knowledge != nil {
			rt.Retrieval.Legacy = s.Knowledge.Retrieve
			if rt.Retrieval.Space != nil {
				rt.Retrieval.Image = files.QueryImage
			}
			if owner.Run != "" {
				attachments := s.files(j)
				rt.Models.AttachmentFiles = attachments
				rt.Models.Attachments = func(ctx context.Context, segment string) ([]engine.File, error) {
					return s.segmentImages(ctx, attachments, owner, segment, nil)
				}
			}
		}
		return rt
	}
	prog.Engine = runtime(o, plan).Engine()
	prog.Engine.FileURL = files.URL
	if s.MaxSteps > 0 {
		prog.Engine.MaxSteps = s.MaxSteps
	}
	if s.MaxTime > 0 {
		prog.Engine.MaxTime = s.MaxTime
	}
	prog.Engine.Parallelism = s.Parallelism
	return prog
}

// LocalFileMapping applies the same type inference as the run-time resolver.
func LocalFileMapping(id, extension, media string) engine.Fields {
	return engine.Fields{"type": adapter.FileKind(extension, media), "transfer_method": "local_file", "upload_file_id": id}
}

// InputFiles resolves uploads for the supplied authenticated owner, sharing
// the same file policy across conversations, workflow inputs and callbacks.
func (s *Service) InputFiles(o domain.RunOwner) nodes.InputFileResolver {
	return s.files(domain.Job{Execution: domain.Execution{Owner: o}}).Resolve
}

// History detaches the message records before any file or network access.
func (s *Service) History(ctx context.Context, o domain.RunOwner, message string, limit int, resolve nodes.InputFileResolver) ([]nodes.Turn, error) {
	rows, err := s.Runs.History(ctx, o, message, limit)
	if err != nil {
		return nil, err
	}
	return resolveTurns(ctx, rows, resolve)
}

func (s *Service) AnswerHistory(ctx context.Context, o domain.RunOwner, latest string) ([]nodes.Turn, error) {
	rows, err := s.Runs.AnswerHistory(ctx, o, latest)
	if err != nil {
		return nil, err
	}
	return resolveTurns(ctx, rows, s.InputFiles(o))
}

func resolveTurns(ctx context.Context, rows []repo.MemoryTurn, resolve nodes.InputFileResolver) ([]nodes.Turn, error) {
	turns := make([]nodes.Turn, len(rows))
	for i, row := range rows {
		turn := &turns[i]
		turn.ID, turn.User, turn.Assistant = row.ID, row.User, row.Assistant
		for _, f := range row.Files {
			item, err := resolve(ctx, engine.Fields{"id": f.ID, "type": f.Type, "transfer_method": f.TransferMethod, "url": f.SourceUrl, "reference": f.FileID}, false)
			if err != nil {
				return nil, err
			}
			if f.BelongsTo != nil && *f.BelongsTo == "assistant" {
				turn.AssistantFiles = append(turn.AssistantFiles, item)
			} else {
				turn.Files = append(turn.Files, item)
			}
		}
	}
	return turns, nil
}

// MessageTools shares the verified plugin, API and MCP bindings with
// standalone agents. Storage writes are fenced by the message task.
func (s *Service) MessageTools(e domain.Execution, writer adapter.FileWriter) (nodes.ToolRuntime, error) {
	o := e.Owner
	if !o.ToolOwner(e.Message) || o.Valid() || uuid.Validate(e.Task) != nil || s.Knowledge == nil || s.Providers == nil || writer == nil {
		return nodes.ToolRuntime{}, domain.ErrNoRun
	}
	f := s.files(domain.Job{Execution: e})
	f.Writer = writer
	return s.agentTools(e, f), nil
}

// PluginTools shares the available tool types, but has no app access,
// message owner, task lease, or author-supplied file defaults.
func (s *Service) PluginTools(tenant, user string, writer adapter.FileWriter) (nodes.ToolRuntime, error) {
	o := domain.RunOwner{Tenant: tenant, User: user, Role: "end-user", Mode: "plugin"}
	if !o.PluginTool() || writer == nil || s.Knowledge == nil || s.Providers == nil {
		return nodes.ToolRuntime{}, domain.ErrNoRun
	}
	e := domain.Execution{Owner: o, Origin: "service-api", Session: user}
	files := s.files(domain.Job{Execution: e})
	files.Writer = writer
	return s.agentTools(e, files), nil
}

func (s *Service) agentTools(e domain.Execution, f *adapter.Files) nodes.ToolRuntime {
	o := e.Owner
	tools := adapter.ToolProviders{MCPIdentity: s.mcpIdentity, RenewMCP: s.Providers.RenewMCP, Sandbox: s.ToolSandbox, Resolver: s.Providers, Models: s.Client, Speech: s.Client, Builtin: usecase.BuiltinTools{Owner: o, Message: e.Message, Resolver: s.Providers, Client: s.Client}, Store: s.Providers.Store, Vault: s.Providers.Vault, Files: f}
	resolve := func(ctx context.Context, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
		if spec.Provider == "workflow" {
			return s.messageWorkflow(ctx, e, f, spec)
		}
		return tools.Resolve(ctx, spec)
	}
	return nodes.ToolRuntime{Files: f, Resolve: resolve, ResolveFile: func(ctx context.Context, ref engine.Fields) (engine.File, error) { return f.Resolve(ctx, ref, false) }}
}

func (s *Service) AgentFunction(ctx context.Context, o domain.RunOwner, rt nodes.ToolRuntime, spec nodes.ToolSpec) (nodes.AgentFunction, error) {
	if !o.Principal().Valid() || rt.Resolve == nil {
		return nodes.AgentFunction{}, domain.ErrNoRun
	}
	binding, err := rt.Resolve(ctx, spec)
	if err != nil {
		return nodes.AgentFunction{}, err
	}
	return nodes.BindAgentFunction(ctx, spec, binding, func(ctx context.Context, token string) (string, error) { return s.decrypt(ctx, o.Tenant, token) })
}

func (s *Service) AgentSessions(allocator domain.AgentAllocator) usecase.AgentSessions {
	return usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: s.Runs.Pool}, Allocator: allocator}
}

// MessageAgent uses the same deployment service and file access policy as
// Agent nodes. It never invents a workflow identity for a chat message.
func (s *Service) MessageAgent(e domain.Execution, writer adapter.FileWriter) (nodes.NativeRuntime, error) {
	rt := s.Runtime.Native
	if rt.Backend == nil || rt.Sessions == nil {
		return rt, domain.ErrAgentUnavailable
	}
	tools, err := s.MessageTools(e, writer)
	if err != nil {
		return rt, err
	}
	return s.messageAgent(e, tools), nil
}

func (s *Service) messageAgent(e domain.Execution, tools nodes.ToolRuntime) nodes.NativeRuntime {
	rt := s.Runtime.Native
	rt.Owner, rt.InvokeFrom, rt.Trace = e.Owner, e.Origin, e.TraceSession
	rt.Tracing, rt.TraceSession = s.Admission.Tracing, e.TraceSession
	s.bindAgentResources(&rt, e, tools)
	rt.Models = nodes.ModelRuntime{Client: s.Client, Files: tools.Files, Resolve: usecase.BindMessageModel(e.Owner, e.Message, s.Providers)}
	return rt
}

// ConnectAgent wires the same control-plane client into standalone and
// workflow Agent runtimes. It must be called before serving requests.
func (s *Service) ConnectAgent(base, token string, idle, download time.Duration, reconnects int) (func(), error) {
	client, err := adapter.NewAgentBackend(base, token, idle, reconnects)
	if err != nil {
		return nil, err
	}
	inspector := client.Inspector(download)
	s.AgentInspector = inspector
	s.AgentResources = client
	s.Runtime.Native.Backend = client
	s.Runtime.Native.Sessions = s.AgentSessions(client)
	return func() { client.Close(); inspector.Close() }, nil
}

func (s *Service) mcpIdentity(ctx context.Context, owner domain.RunOwner, audience string) (string, error) {
	auth := s.Providers.Auth
	principal := owner.Principal()
	if auth == nil || auth.Config.Edition != "ENTERPRISE" || auth.Enterprise == nil || !principal.Valid() {
		return "", commercial.ErrMCPIdentity
	}
	return auth.Enterprise.IssueMCPIdentity(ctx, commercial.MCPPrincipal{
		Tenant: principal.Tenant, User: principal.User, App: principal.App, Role: principal.StoredRole(), Audience: audience,
	})
}

func (s *Service) authorizeTools(ctx context.Context, r Request, e *domain.Execution) error {
	if r.Origin != "web-app" {
		return checkRunAccess(r.Origin, e.Definition.Graph)
	}
	err := identity.CheckServiceGraph(e.Definition.Graph)
	required := errors.Is(err, identity.ErrAppAuth)
	if err != nil && !required {
		return identity.ErrAppBroken
	}
	if !required && r.Connections.Revision == nil && r.Connections.Connections == nil {
		return nil
	}
	if s.Personal == nil || e.Owner.Role != "end-user" {
		return identity.ErrAppBroken
	}
	conversation := e.Owner.Conversation
	if r.FreshConversation {
		conversation = ""
	}
	selections, err := s.Personal.PrepareGuestRun(ctx, e.Owner.Guest(), e.Owner.Workflow, conversation, required, r.Connections)
	if err != nil {
		return err
	}
	if required != (selections != nil) {
		return identity.ErrAppBroken
	}
	e.Connections = selections
	return nil
}
