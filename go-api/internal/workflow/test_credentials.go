package workflow

import (
	"context"
	"errors"
	"sync"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type TestCredential struct {
	Check      *provider.CredentialCheck `json:"check"`
	Credential *string                   `json:"credential_id"`
	Node       string                    `json:"node_id"`
	Nodes      []string                  `json:"node_ids"`
	Status     string                    `json:"status"`
}

type TestReadiness struct {
	Credentials []TestCredential `json:"credentials"`
	Ready       bool             `json:"ready"`
}

func (s *Service) Preflight(ctx context.Context, p domain.Principal) (TestReadiness, error) {
	v, err := s.Runs.Definition(ctx, domain.Target{Principal: p, Draft: true})
	if errors.Is(err, domain.ErrNoWorkflow) {
		return TestReadiness{}, app.Invalid("Workflow draft not found.")
	}
	if err != nil {
		return TestReadiness{}, err
	}
	return s.testReadiness(ctx, p, v.Graph, "")
}

func (s *Service) testReadiness(ctx context.Context, p domain.Principal, graph, node string) (TestReadiness, error) {
	ready := TestReadiness{Credentials: []TestCredential{}, Ready: true}
	if p.Role != "account" || !p.Valid() {
		return TestReadiness{}, domain.ErrNoWorkflow
	}
	g, err := app.InspectGraph([]byte(graph), true)
	if err != nil {
		return TestReadiness{}, err
	}
	sources, err := g.ToolSources(node)
	if err != nil {
		return TestReadiness{}, err
	}
	for _, src := range sources {
		if !src.EndUser {
			continue
		}
		if len(ready.Credentials) == 0 {
			if err := s.testAccess(ctx, p); err != nil {
				return TestReadiness{}, err
			}
		}
		_, check, err := s.testTool(ctx, p, src, src.Tool)
		if ctx.Err() != nil {
			return TestReadiness{}, ctx.Err()
		}
		item := testCredential(src, check, err)
		ready.Credentials = append(ready.Credentials, item)
		ready.Ready = ready.Ready && item.Status == "connected"
	}
	return ready, nil
}

func (s *Service) testTool(ctx context.Context, p domain.Principal, src app.ToolSource, tool string) (provider.ToolRequest, *provider.CredentialCheck, error) {
	if p.Role != "account" || !src.EndUser || src.TestCredential == "" {
		return provider.ToolRequest{}, nil, provider.ErrCredentialMissing
	}
	id, err := provider.ToolID(src.Provider)
	if err != nil {
		return provider.ToolRequest{}, nil, err
	}
	return s.Providers.ResolveTestTool(ctx, provider.Scope{Tenant: p.Tenant, Account: p.User}, id, tool, src.TestCredential, src.Allowed)
}

func testCredential(src app.ToolSource, check *provider.CredentialCheck, err error) TestCredential {
	item := TestCredential{Node: src.Node, Nodes: src.Nodes, Credential: &src.TestCredential, Check: check, Status: "temporarily_unavailable"}
	switch {
	case errors.Is(err, provider.ErrCredentialMissing):
		item.Status = "disconnected"
		item.Credential = nil
	case errors.Is(err, provider.ErrCredentialType):
		item.Status = "incompatible"
	case check != nil && check.Status == "invalid":
		item.Status = "invalid"
		if check.Reason != nil && (*check.Reason == "credential_expired" || *check.Reason == "credential_revoked") {
			item.Status = "reconnect_required"
		}
	case err == nil && check != nil && (check.Status == "valid" || check.Status == "unsupported"):
		item.Status = "connected"
	}
	return item
}

type TestNotReady struct{ TestReadiness }

func (e *TestNotReady) Error() string { return "Required test credentials are not ready." }
func (e *TestNotReady) Details() map[string]any {
	return map[string]any{"credentials": e.Credentials, "ready": e.Ready}
}

func (s *Service) requireTestCredentials(ctx context.Context, p domain.Principal, graph, node string) error {
	result, err := s.testReadiness(ctx, p, graph, node)
	if err != nil {
		return err
	}
	if !result.Ready {
		return &TestNotReady{result}
	}
	return nil
}

func (s *Service) testAccess(ctx context.Context, p domain.Principal) error {
	creator, role, err := s.Runs.DraftBuilder(ctx, p)
	if err != nil {
		return err
	}
	allowed := role == "owner" || role == "admin" || role == "editor"
	auth := s.Providers.Auth
	if auth.Config.RBACEnabled {
		allowed = creator == p.User
		if !allowed {
			allowed, err = auth.Enterprise.CheckAccess(ctx, p.Tenant, p.User, "app_test_and_run", "app", p.App)
			if err != nil {
				return err
			}
		}
	}
	if !allowed {
		return app.ErrForbidden
	}
	return nil
}

// Tool sources live in the immutable run graph, including references outside
// the selected branch. Only the graph is cached. Access, visibility and
// credentials are resolved again every time the node runs.
func (s *Service) toolSource(j domain.Job, owner domain.RunOwner, plan *engine.Plan, tools *WorkflowTools) func(context.Context, nodes.ToolSpec) (provider.ToolRequest, func(context.Context) error, error) {
	graph := sync.OnceValues(func() (app.Graph, error) {
		if owner == j.Owner {
			return app.InspectGraph([]byte(j.Definition.Graph), true)
		}
		for _, source := range tools.sources {
			if source.plan == plan && source.row.App == owner.App && source.row.Workflow == owner.Workflow {
				return app.InspectGraph([]byte(source.row.Graph), true)
			}
		}
		return app.Graph{}, provider.ErrInvalid
	})
	return func(ctx context.Context, spec nodes.ToolSpec) (provider.ToolRequest, func(context.Context) error, error) {
		var empty provider.ToolRequest
		g, err := graph()
		if err != nil {
			return empty, nil, err
		}
		sources, err := g.ToolSources(spec.Node)
		if err != nil || len(sources) != 1 {
			return empty, nil, provider.ErrInvalid
		}
		src := sources[0]
		if src.ProviderType != spec.Provider || src.Provider != spec.ID {
			return empty, nil, provider.ErrInvalid
		}
		if !src.EndUser {
			id, err := provider.ToolID(src.Provider)
			if err != nil {
				return empty, nil, err
			}
			req, err := s.Providers.ResolveTool(ctx, usecase.ProviderScope(owner), id, spec.Name, src.Credential)
			return req, nil, err
		}
		if owner == j.Owner && j.Origin == "web-app" && j.Connections != nil && s.Personal != nil && j.Connections.ValidFor(owner.Guest(), owner.Workflow) {
			return s.Personal.ResolveGuestTool(ctx, *j.Connections, j.Definition.Graph, spec.Node, spec.Name)
		}
		if owner != j.Owner || j.Origin != "debugger" || j.Definition.Version != "draft" {
			return empty, nil, provider.ErrCredentialMissing
		}
		p := owner.Principal()
		if err = s.testAccess(ctx, p); err != nil {
			return empty, nil, err
		}
		req, _, err := s.testTool(ctx, p, src, spec.Name)
		return req, nil, err
	}
}
