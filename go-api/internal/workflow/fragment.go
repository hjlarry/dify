package workflow

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// Resolve the default model before the first event so configuration and
// entitlement failures keep their normal HTTP status.
func (s *Service) FragmentModel(ctx context.Context, p domain.Principal, mode string) (provider.Model, error) {
	sc := provider.Scope{Tenant: p.Tenant, Account: p.User}
	m, err := s.Providers.Resolve(ctx, sc, provider.Target{Type: "llm"})
	if err != nil {
		return provider.Model{}, editorModelError(err)
	}
	if m.Tenant != p.Tenant || m.Type != "llm" || m.Name == "" {
		return provider.Model{}, provider.ErrPluginIdentity
	}
	m.CreatedBy, m.App, m.User, m.AppType = "workflow_generation", p.App, p.User, "workflow"
	if mode == "advanced-chat" {
		m.AppType = "chatflow"
	}
	return m, nil
}

func (s *Service) fragmentDatasets(ctx context.Context, query string, page int) provider.Object {
	failure := provider.Object{"error": "Knowledge base search unavailable"}
	if s.Knowledge == nil || page > math.MaxInt/20 {
		return failure
	}
	scope, err := s.Knowledge.Console(ctx, "", "", false)
	if err != nil {
		return failure
	}
	result, err := s.Knowledge.List(ctx, scope, knowledge.DatasetFilter{FilterPage: knowledge.FilterPage{Page: page, Limit: 20, Keyword: strings.TrimSpace(fmt.Sprintf("%.100s", query))}})
	if err != nil {
		return failure
	}
	items := []provider.Object{}
	for _, row := range result.Data {
		description, _ := row["description"].(string)
		count := row["document_count"]
		if count == nil {
			count = 0
		}
		items = append(items, provider.Object{"id": row["id"], "name": row["name"], "description": fmt.Sprintf("%.300s", description), "indexing_technique": row["indexing_technique"], "document_count": count, "usable": row["embedding_available"] != false})
	}
	var next any
	if result.More {
		next = page + 1
	}
	return provider.Object{"knowledge_bases": items, "total": result.Total, "next_page": next}
}

func (s *Service) GenerateFragment(ctx context.Context, m provider.Model, r fragment.Request, emit func(provider.Object) error) error {
	model := fragment.Model{Provider: m.ID.String(), Name: m.Name}
	sc := provider.Scope{Tenant: m.Tenant, Account: m.User}
	tools := sync.OnceValue(func() []provider.AuthoringTool { return s.Providers.AuthoringTools(ctx, m.Tenant) })
	models := sync.OnceValues(func() ([]provider.Object, error) { return s.Providers.AvailableModels(ctx, sc, "llm") })
	var session *fragment.Session
	opts := fragment.EditorOptions{
		Model: model, Chat: m.AppType == "chatflow", Catalog: app.WorkflowDefaults(config.HTTPRequestNode()),
		Tool: func(op fragment.Operation) (provider.Object, error) { return session.ToolSettings(op, tools) },
	}
	resolver := fragment.Resolver{ParsePython: func(source string) (fragment.PythonSignature, error) {
		return s.ToolSandbox.PythonSignature(ctx, source)
	}}
	var err error
	session, err = fragment.NewSession(r, opts, resolver)
	if err != nil {
		return &usecase.FragmentError{Message: "Could not validate the generated canvas edits (EditError)."}
	}
	lookup := func(ctx context.Context, name string, args provider.Object) any {
		query, _ := args["query"].(string)
		switch name {
		case "list_models":
			rows, err := models()
			if err != nil {
				return provider.Object{"error": "Model search unavailable"}
			}
			return session.ListModels(rows, query, fragment.Integer(args["offset"]))
		case "search_knowledge_bases":
			return s.fragmentDatasets(ctx, query, max(1, fragment.Integer(args["page"])))
		case "search_tools":
			return provider.Object{"matches": generation.SearchInstalled(tools(), query)}
		case "search_marketplace":
			if !fragment.ValidMarketQuery(query) {
				return provider.Object{"error": "Marketplace disabled or invalid plugin name"}
			}
			packages, err := s.Providers.DiscoverToolPackages(ctx, m.Tenant, query)
			switch {
			case errors.Is(err, provider.ErrInvalid):
				return provider.Object{"error": "Marketplace disabled or invalid plugin name"}
			case errors.Is(err, provider.ErrProtocol):
				return provider.Object{"error": "Marketplace declaration unavailable"}
			case err != nil:
				return provider.Object{"error": "Marketplace unavailable"}
			}
			return session.DiscoverPackages(packages)
		}
		return provider.Object{"error": "Unknown tool. Use the declared tools only."}
	}
	generator := usecase.Generator{Client: s.Client, Model: m}
	return generator.EditCanvas(ctx, r, session, model, lookup, emit)
}
