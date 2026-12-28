package nodes

import (
	"context"
	"time"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Runtime is scoped to one workflow invocation. Nested workflow tools get
// their own bindings and form a new registry against the pinned child plan.
type Runtime struct {
	Owner       domain.RunOwner
	Files       FileAccess
	TriggerFile TriggerFile
	Forms       FormResolver
	Sandbox     interface {
		CodeRunner
		Renderer
	}
	CodeLimits    CodeLimits
	TemplateLimit int
	HTTP          HTTPOptions
	Documents     document.Extractor
	DocumentLimit int64
	Models        ModelRuntime
	Tools         ToolRuntime
	Retrieval     RetrievalRuntime
	Strategy      StrategyClient
	Native        NativeRuntime
}

// Container entries normally advance in the dispatcher without a worker.
// Standalone entry execution has the same empty success as Graphon.
func containerStart(ctx context.Context, _ engine.Invocation, _ engine.Emit) (engine.Result, error) {
	return engine.Result{}, ctx.Err()
}

func (rt Runtime) tools() ToolRuntime {
	tools := rt.Tools
	if tools.Depth == 0 {
		tools.Depth = 5
	}
	if rt.Files != nil {
		tools.Files = rt.Files
	}
	return tools
}

func (rt Runtime) Registry() engine.Registry {
	tools := rt.tools()
	models, request := rt.Models, rt.HTTP
	if rt.Files != nil {
		models.Files, request.Files = rt.Files, rt.Files
	}
	if rt.Sandbox != nil {
		models.Renderer = rt.Sandbox
	}
	native := rt.Native
	native.Models, native.Owner = models, rt.Owner
	legacy := AgentRuntime{Owner: rt.Owner, Models: models, Client: rt.Strategy, Tools: tools}
	retrieval := rt.Retrieval
	o := rt.Owner
	retrieval.Caller = knowledge.Caller{Tenant: o.Tenant, App: o.App, User: o.User, Role: o.Role, Workflow: o.Workflow, Run: o.Run}
	trigger := Trigger(rt.TriggerFile)
	return engine.Registry{
		{Type: "start", Version: "1"}:                  Start,
		{Type: "trigger-schedule", Version: "1"}:       trigger,
		{Type: "trigger-webhook", Version: "1"}:        trigger,
		{Type: "trigger-plugin", Version: "1"}:         trigger,
		{Type: "answer", Version: "1"}:                 Answer,
		{Type: "end", Version: "1"}:                    End,
		{Type: "if-else", Version: "1"}:                IfElse,
		{Type: "iteration", Version: "1"}:              Iteration,
		{Type: "iteration-start", Version: "1"}:        containerStart,
		{Type: "loop", Version: "1"}:                   Loop,
		{Type: "loop-start", Version: "1"}:             containerStart,
		{Type: "loop-end", Version: "1"}:               LoopEnd,
		{Type: "human-input", Version: "1"}:            HumanInput(rt.Forms),
		{Type: "assigner", Version: "1"}:               AssignV1,
		{Type: "assigner", Version: "2"}:               AssignV2,
		{Type: "variable-aggregator", Version: "1"}:    Aggregate,
		{Type: "list-operator", Version: "1"}:          ListOperator,
		{Type: "code", Version: "1"}:                   Code(rt.Sandbox, rt.CodeLimits),
		{Type: "template-transform", Version: "1"}:     TemplateTransform(rt.Sandbox, rt.TemplateLimit),
		{Type: "document-extractor", Version: "1"}:     DocumentExtractor(rt.Files, rt.Documents, rt.DocumentLimit),
		{Type: "http-request", Version: "1"}:           HTTPRequest(request),
		{Type: "tool", Version: "1"}:                   Tool(tools),
		{Type: "llm", Version: "1"}:                    LLM(models),
		{Type: "question-classifier", Version: "1"}:    QuestionClassifier(models),
		{Type: "parameter-extractor", Version: "1"}:    ParameterExtractor(models),
		{Type: "knowledge-retrieval", Version: "1"}:    KnowledgeRetrieval(retrieval),
		{Type: "knowledge-retrieval-v2", Version: "1"}: KnowledgeSpaces(retrieval),
		{Type: "agent", Version: "1"}:                  Agent(legacy),
		{Type: "agent", Version: "2"}:                  NativeAgent(native),
	}
}

// Engine uses Dify's defaults. Hosts may override limits and sinks on the
// returned value before the first dispatch or checkpoint restoration.
func (rt Runtime) Engine() engine.Engine {
	return engine.Engine{RunID: rt.Owner.Run, Registry: rt.Registry(), MaxTime: time.Hour, MaxSteps: 500, ResumeLoop: ResumeLoop, ResumeWorkflow: rt.tools().Resume}
}
