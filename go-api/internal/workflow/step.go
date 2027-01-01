package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type debugPlan struct {
	job       domain.Job
	plan      *engine.Plan
	files     *adapter.Files
	variables *engine.Pool
}

func (s *Service) draftValue(ctx context.Context, files *adapter.Files, v domain.DraftValue) (engine.Value, error) {
	body := []byte(v.Body)
	kind := engine.Kind(v.Kind)
	if v.Upload != "" {
		if files.Storage.Store == nil || files.Storage.Objects == nil {
			return engine.Value{}, ErrVariables
		}
		tenant := files.Job.Owner.Tenant
		upload, err := files.Storage.Store.Upload(ctx, tenant, v.Upload)
		if err != nil || upload.Tenant != tenant || upload.AgentRun != "" {
			return engine.Value{}, ErrVariables
		}
		body, err = files.Storage.Bytes(ctx, upload)
		if err != nil {
			return engine.Value{}, ErrVariables
		}
		kind = engine.Kind(v.OriginalKind)
		if kind == engine.String {
			return engine.NewValue(string(body))
		}
	}
	return engine.RestoreValue(ctx, kind, body, files.URL)
}

func (s *Service) debug(ctx context.Context, r Request, id string, preview bool) (debugPlan, error) {
	var d debugPlan
	p := r.Target.Principal
	if !r.Target.Draft || p.Role != "account" || r.Origin != "debugger" {
		return d, domain.ErrNoWorkflow
	}
	v, err := s.Runs.Definition(ctx, r.Target)
	if err != nil {
		return d, err
	}
	if r.ExpectedGraph != "" && r.ExpectedGraph != v.Graph {
		return d, domain.ErrRunConflict
	}
	plan, err := Compiler().CompileNode([]byte(v.Graph), id)
	if errors.Is(err, engine.ErrMissingNode) {
		return d, identity.Reject(404, "not_found", "Node not found")
	}
	if err != nil {
		return d, inputError(err)
	}
	n, _ := plan.Node(id)
	if preview && n.Type != "human-input" {
		return d, identity.Reject(400, "invalid_param", "Node type must be human-input.")
	}
	if !preview {
		if err = s.requireTestCredentials(ctx, p, v.Graph, id); err != nil {
			return d, err
		}
	}
	start := n.Type == "start" || strings.HasPrefix(n.Type, "trigger-")
	bindings := nodes.DebugInputs(plan)
	if r.RejectUnreadInputs && !start {
		r.Inputs, err = nodes.StrictDebugInputs(bindings, r.Inputs)
		if err != nil {
			return d, inputError(err)
		}
	}
	wanted := map[string]map[string]bool{"sys": {}}
	for _, b := range bindings {
		if b.Path[0] == "env" {
			continue
		}
		if wanted[b.Path[0]] == nil {
			wanted[b.Path[0]] = map[string]bool{}
		}
		wanted[b.Path[0]][b.Path[1]] = true
	}
	values, err := s.Runs.DraftValues(ctx, p, slices.Sorted(maps.Keys(wanted)))
	if err != nil {
		return d, err
	}
	o := domain.RunOwner{Tenant: p.Tenant, App: p.App, User: p.User, Role: p.Role, Workflow: v.ID, Mode: v.Mode, Run: uuid.NewString()}
	if v.Mode == "advanced-chat" && !preview {
		var preferred string
		for _, x := range values {
			if x.Node == "sys" && x.Name == "conversation_id" {
				_ = json.Unmarshal([]byte(x.Body), &preferred)
			}
		}
		o.Conversation, err = s.Runs.StepConversation(ctx, p, preferred)
		if err != nil {
			return d, err
		}
	}
	j := domain.Job{Execution: domain.Execution{Definition: v, Owner: o, Task: uuid.NewString(), Origin: "debugger", Session: p.User, Trigger: "debugging", Trace: r.Trace, TraceSession: r.TraceSession, Inputs: json.RawMessage("{}"), Query: r.Query, Entry: id}}
	files := s.files(j)
	supplied, err := nodes.SystemFiles(ctx, v.Features, r.Files, files.Resolve)
	if err != nil {
		return d, inputError(err)
	}
	sys := engine.Fields{"user_id": p.User, "app_id": p.App, "workflow_id": v.ID, "files": supplied, "timestamp": time.Now().Unix()}
	if v.Mode == "advanced-chat" {
		sys["conversation_id"], sys["dialogue_count"] = o.Conversation, 1
	}
	if v.Mode == "advanced-chat" || r.Query != "" {
		sys["query"] = r.Query
	}
	b := Bootstrap{System: sys, Environment: v.Environment, Conversation: v.Conversation, Tenant: p.Tenant, MaxVariableSize: s.MaxVariableSize}
	if start {
		sys["workflow_run_id"] = o.Run
		b.Conversation = ""
		b.Inputs = r.Inputs
		if n.Type == "start" {
			args, err := nodes.PrepareInputs(ctx, n, r.Inputs, files.Resolve)
			if err != nil {
				return d, inputError(err)
			}
			b.Inputs, b.InputOrder = args.Inputs, args.Order
		}
	}
	vars, err := NewRunPool(ctx, plan, b, s.decrypt)
	if err != nil {
		return d, err
	}
	for _, x := range values {
		if !wanted[x.Node][x.Name] || x.Node == "sys" && (x.Name == "query" && r.Query != "" || x.Name == "files" && len(supplied) > 0) {
			continue
		}
		val, err := s.draftValue(ctx, files, x)
		if err != nil {
			return d, err
		}
		path := engine.Selector{x.Node, x.Name}
		w, found := vars.Variable(path)
		if x.Node == "conversation" && !found {
			continue
		}
		w.Selector, w.Value = path, val
		if _, err = vars.Apply(w); err != nil {
			return d, err
		}
	}
	if err = nodes.ApplyDebugInputs(ctx, vars, bindings, r.Inputs, files.Resolve); err != nil {
		return d, inputError(err)
	}
	return debugPlan{job: j, plan: plan, files: files, variables: vars}, nil
}

func (s *Service) SingleNode(ctx context.Context, r Request, id string) (json.RawMessage, error) {
	d, err := s.debug(ctx, r, id, false)
	if err != nil {
		return nil, err
	}
	j := d.job
	o := j.Owner
	tools, err := LoadWorkflowTools(ctx, o.Tenant, d.plan, s.Cache, s.Providers.Store.WorkflowTool)
	if err != nil {
		return nil, err
	}
	n, _ := d.plan.Node(id)
	parent, _ := n.Data()["container_id"].(string)
	step := &repo.DebugStep{Runs: s.Runs, Node: id, Nested: parent != ""}
	d.files.Writer = step
	j.Tools = tools.Bindings()
	prog := s.program(j, d.plan, tools, d.files)
	prog.Engine.RunID = o.Run
	history := usecase.NewHistory(step, j, domain.Position{})
	out, err := prog.Engine.Run(ctx, d.plan, d.variables, func(ctx context.Context, e engine.Event) error {
		if e.NodeID != id || e.Hidden || e.ContainerID != "" {
			return nil
		}
		switch e.Kind {
		case engine.NodeRunPauseRequested:
			if e.PauseReason.WaitType == domain.ExternalAgentWait {
				return history.Observe(ctx, e)
			}
		case engine.NodeRunStarted, engine.NodeRunSucceeded, engine.NodeRunFailed, engine.NodeRunException:
			return history.Observe(ctx, e)
		}
		return nil
	})
	reason := "Node execution interrupted"
	if out.Status == engine.Paused {
		reason = "Node did not return a result"
	}
	if closeErr := step.Interrupt(ctx, o, reason); closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	if step.Started.ID != "" {
		s.Enterprise.Workflow(ctx, telemetry.Scope{Tenant: o.Tenant, App: o.App}, step.Started.ID, j.Trace, true)
	}
	if tracer := s.Admission.Tracing; tracer != nil && n.Type == "agent" && n.Version == "2" && step.Started.ID != "" {
		tracer.CompletePreview(ctx, o, step.Started.ID)
	}
	if err != nil {
		var failure *engine.NodeError
		if n.Type == "agent" && n.Data()["agent_node_kind"] == "external_a2a" && errors.As(err, &failure) {
			return nil, inputError(failure)
		}
		return nil, err
	}
	if step.Started.ID == "" {
		return nil, domain.ErrRunConflict
	}
	return s.DebugResult(ctx, o.Principal(), o.Workflow, id, step.Started.ID)
}

func (s *Service) RunContainer(ctx context.Context, r Request, id, kind string) (domain.Execution, error) {
	var invalid domain.Execution
	d, err := s.debug(ctx, r, id, false)
	if err != nil {
		return invalid, err
	}
	n, _ := d.plan.Node(id)
	if (kind != "iteration" && kind != "loop") || n.Type != kind {
		return invalid, identity.Reject(400, "invalid_param", "Expected a "+kind+" node")
	}
	e := d.job.Execution
	e.DebugContainer = true
	e.Arguments, err = usecase.SealDebugPool(ctx, s.Providers.Vault, e.Owner, d.variables)
	if err != nil {
		return invalid, err
	}
	tools, err := LoadWorkflowTools(ctx, e.Owner.Tenant, d.plan, s.Cache, s.Providers.Store.WorkflowTool)
	if err != nil {
		return invalid, err
	}
	e.Tools = tools.Bindings()
	if err = s.Admission.Schedule(ctx, e); err != nil {
		return invalid, err
	}
	return e, nil
}

func (s *Service) PreviewForm(ctx context.Context, r Request, id, action string, data engine.Fields) (engine.Fields, error) {
	d, err := s.debug(ctx, r, id, true)
	if err != nil {
		return nil, err
	}
	n, _ := d.plan.Node(id)
	in := engine.Invocation{ID: uuid.NewString(), Node: n, Variables: d.variables, RunID: d.job.Owner.Run}
	def, _, err := nodes.RenderForm(in, time.Now())
	if err != nil {
		return nil, err
	}
	if action == "" {
		return engine.Fields{"form_id": id, "node_id": id, "node_title": def.Title, "form_content": def.Rendered, "inputs": def.Inputs, "actions": def.Actions,
			"display_in_ui": nil, "form_token": nil, "resolved_default_values": def.Defaults, "expiration_time": nil}, nil
	}
	body, err := nodes.NormalizeSubmission(ctx, def, action, data, false, d.files.Resolve)
	if err != nil {
		return nil, err
	}
	fn := nodes.HumanInput(func(context.Context, engine.Invocation) (nodes.Form, error) {
		return nodes.Form{ID: in.ID, NodeID: id, Status: "submitted", Action: action, Content: def.Rendered, Data: body}, nil
	})
	result, err := fn(ctx, in, nil)
	if err != nil {
		return nil, inputError(err)
	}
	parent, _ := n.Data()["container_id"].(string)
	values, err := usecase.DraftOutputs(domain.NodeRecord{ID: in.ID, Node: id, Type: n.Type, Status: "succeeded"}, result, parent != "")
	if err != nil {
		return nil, err
	}
	if err = s.Runs.SaveFormPreview(ctx, r.Target.Principal, d.job.Definition, values); err != nil {
		return nil, err
	}
	return usecase.FormOutputs(result), nil
}

func (s *Service) TestDelivery(ctx context.Context, r Request, id, method string) error {
	d, err := s.debug(ctx, r, id, true)
	if err != nil {
		return err
	}
	if err = s.Admission.CheckMail(ctx, r.Target.Tenant); err != nil {
		if errors.Is(err, usecase.ErrEmailPlan) {
			return inputError(err)
		}
		return err
	}
	forms := s.FormService()
	if forms == nil {
		return identity.Reject(400, "invalid_param", "Mail client is not initialized.")
	}
	n, _ := d.plan.Node(id)
	return forms.TestDelivery(ctx, d.job, engine.Invocation{ID: uuid.NewString(), Node: n, Variables: d.variables}, method)
}
