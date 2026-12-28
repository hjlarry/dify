package workflow

import (
	"context"
	"time"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// A tool inside an agent turn is a blocking invocation and has no
// independent resume channel. Reject interactive nodes before any effects.
func blockingPlan(plan *engine.Plan) bool {
	for _, id := range plan.NodeIDs() {
		n, _ := plan.Node(id)
		switch n.Type {
		case "human-input":
			return false
		case "loop", "iteration":
			child, err := n.Child()
			if err != nil || !blockingPlan(child) {
				return false
			}
		}
	}
	return true
}

// Pin the tool provider and all nested versions when constructing the
// declaration. Each invocation receives an isolated pool and engine, while
// artifact writes remain owned by the admitted parent message.
func (s *Service) messageWorkflow(ctx context.Context, parent domain.Execution, files *adapter.Files, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
	var empty nodes.ToolBinding
	tenant := parent.Owner.Tenant
	lookup := s.Providers.Store.WorkflowTool
	row, err := lookup(ctx, tenant, spec.ID)
	if err != nil {
		return empty, err
	}
	if row.Name != spec.Name || row.Version == "" || row.Version == "draft" || row.Kind != "" && row.Kind != "standard" {
		return empty, provider.ErrMissing
	}
	if parent.Owner.Role == "end-user" {
		if err = identity.CheckServiceGraph(row.Graph); err != nil {
			return empty, err
		}
	}
	v := domain.Version{ID: row.Workflow, App: row.App, Tenant: tenant, Mode: "workflow", Type: "workflow", Version: row.Version, Kind: row.Kind, Graph: row.Graph, Features: row.Features, Environment: row.Environment}
	plan, err := s.compile(v, "")
	if err != nil {
		return empty, err
	}
	root, _ := plan.Node(plan.RootID())
	if !blockingPlan(plan) {
		return empty, provider.ErrInvalid
	}
	binding, err := nodes.WorkflowDeclaration(root, row)
	if err != nil {
		return empty, err
	}
	tools, err := LoadWorkflowTools(ctx, tenant, plan, s.Cache, lookup)
	if err != nil {
		return empty, err
	}
	for _, source := range tools.sources {
		if !blockingPlan(source.plan) {
			return empty, provider.ErrInvalid
		}
	}
	binding.Invoke = func(ctx context.Context, params engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		form, err := nodes.WorkflowInputs(ctx, root, row.Parameters, row.Features, params, files.Resolve)
		if err != nil {
			return engine.Usage{}, provider.ErrInvalid
		}
		o := domain.RunOwner{Tenant: tenant, App: v.App, Workflow: v.ID, Mode: v.Mode, Run: uuid.NewString(), Role: parent.Owner.Role, User: parent.Owner.User}
		sys := engine.Fields{"user_id": parent.Session, "app_id": o.App, "workflow_id": o.Workflow, "workflow_run_id": o.Run, "files": form.Files, "timestamp": time.Now().Unix()}
		pool, err := NewRunPool(ctx, plan, Bootstrap{Tenant: tenant, Environment: v.Environment, System: sys, Inputs: form.Inputs, InputOrder: form.Order}, s.decrypt)
		if err != nil {
			return engine.Usage{}, err
		}
		e := parent
		e.Owner, e.Definition = o, v
		prog := s.program(domain.Job{Execution: e}, plan, tools, files)
		prog.Engine.RunID = o.Run
		out, err := prog.Engine.Run(ctx, plan, pool, nil)
		if err != nil {
			return out.Usage, err
		}
		if out.Status != engine.Succeeded && out.Status != engine.PartialSucceeded {
			return out.Usage, provider.ErrProtocol
		}
		return out.Usage, nodes.EmitWorkflowTool(ctx, out, files, emit)
	}
	return binding, nil
}
