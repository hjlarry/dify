package workflow

import (
	"context"
	"errors"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type WorkflowLookup func(ctx context.Context, tenant, providerID string) (provider.WorkflowTool, error)

type workflowSource struct {
	row  provider.WorkflowTool
	plan *engine.Plan
}

// WorkflowTools is an immutable set of bindings for one run. Capture every
// reachable provider before dispatch, including references inside containers.
// Repeated or cyclic calls share the plan, never variables or credentials.
type WorkflowTools struct {
	tenant  string
	sources map[string]workflowSource
}

func LoadWorkflowTools(ctx context.Context, tenant string, root *engine.Plan, cache *engine.Cache, lookup WorkflowLookup) (*WorkflowTools, error) {
	if root == nil || tenant == "" || lookup == nil {
		return nil, provider.ErrInvalid
	}
	if cache == nil {
		cache = engine.NewCache(Compiler(), 0)
	}
	tools := &WorkflowTools{tenant: tenant, sources: map[string]workflowSource{}}
	pending := []*engine.Plan{root}
	seen := map[string]bool{}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := pending[0]
		pending = pending[1:]
		for _, id := range p.NodeIDs() {
			n, _ := p.Node(id)
			if n.Type == "iteration" || n.Type == "loop" {
				if child, err := n.Child(); err == nil {
					pending = append(pending, child)
				}
			}
			if n.Type != "tool" {
				continue
			}
			var spec nodes.ToolSpec
			if n.Decode(&spec) != nil || spec.Provider != "workflow" || spec.ID == "" || seen[spec.ID] {
				continue
			}
			seen[spec.ID] = true
			row, err := lookup(ctx, tenant, spec.ID)
			if errors.Is(err, provider.ErrMissing) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if row.App == "" || row.Workflow == "" || row.Version == "" || row.Version == "draft" || (row.Kind != "" && row.Kind != "standard") {
				return nil, provider.ErrMissing
			}
			child, err := cache.Compile(engine.PlanKey{Tenant: tenant, App: row.App, Workflow: row.Workflow, Revision: row.Version}, []byte(row.Graph))
			if err != nil {
				return nil, err
			}
			tools.sources[spec.ID] = workflowSource{row: row, plan: child}
			pending = append(pending, child)
		}
	}
	return tools, nil
}

// Bindings is safe to persist with the invocation. The adapter reloads the
// exact tenant/app/workflow/version on resume, including its encrypted env.
func (t *WorkflowTools) Bindings() map[string]provider.WorkflowTool {
	out := make(map[string]provider.WorkflowTool, len(t.sources))
	for id, source := range t.sources {
		b := source.row
		b.Graph, b.Environment, b.Features = "", "", ""
		out[id] = b
	}
	return out
}

func (t *WorkflowTools) source(spec nodes.ToolSpec) (workflowSource, error) {
	src, ok := t.sources[spec.ID]
	if !ok || spec.Provider != "workflow" || src.row.Name != spec.Name {
		return workflowSource{}, provider.ErrMissing
	}
	return src, nil
}

func (t *WorkflowTools) GraphonSource(caller engine.Node, ref engine.WorkflowReference) (*engine.Plan, error) {
	var spec nodes.ToolSpec
	if caller.Type != "tool" || caller.Decode(&spec) != nil {
		return nil, engine.ErrCheckpoint
	}
	src, err := t.source(spec)
	if err != nil || src.row.App != ref.App || src.row.Workflow != ref.Workflow || src.row.Version != ref.Revision {
		return nil, engine.ErrCheckpoint
	}
	return src.plan, nil
}

type WorkflowCalls struct {
	Owner       domain.RunOwner
	Tools       *WorkflowTools
	Registry    func(domain.RunOwner, *engine.Plan) engine.Registry
	Decrypt     DecryptSecret
	ResolveFile nodes.InputFileResolver
}

func (c WorkflowCalls) Resolve(ctx context.Context, in engine.Invocation, spec nodes.ToolSpec, args engine.Fields) (nodes.WorkflowSource, error) {
	var result nodes.WorkflowSource
	if !c.Owner.Valid() || c.Tools == nil || c.Owner.Tenant != c.Tools.tenant || c.Registry == nil || in.Variables == nil {
		return result, provider.ErrInvalid
	}
	src, err := c.Tools.source(spec)
	if err != nil {
		return result, err
	}
	if c.Owner.Role == "end-user" {
		if err := identity.CheckServiceGraph(src.row.Graph); err != nil {
			return result, err
		}
	}
	root, _ := src.plan.Node(src.plan.RootID())
	form, err := nodes.WorkflowInputs(ctx, root, src.row.Parameters, src.row.Features, args, c.ResolveFile)
	if err != nil {
		return result, err
	}
	sys := in.Variables.ByPrefix("sys")
	sys["app_id"], sys["workflow_id"], sys["files"] = src.row.App, src.row.Workflow, form.Files
	pool, err := NewRunPool(ctx, src.plan, Bootstrap{Tenant: c.Owner.Tenant, Environment: src.row.Environment, System: sys, Inputs: form.Inputs, InputOrder: form.Order}, c.Decrypt)
	if err != nil {
		return result, err
	}
	owner := c.Owner
	owner.App, owner.Workflow, owner.Mode, owner.Conversation = src.row.App, src.row.Workflow, "workflow", ""
	return nodes.WorkflowSource{ID: owner.Workflow, Plan: src.plan, Pool: pool, Registry: c.Registry(owner, src.plan)}, nil
}
