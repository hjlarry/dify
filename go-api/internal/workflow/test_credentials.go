package workflow

import (
	"context"
	"errors"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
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
