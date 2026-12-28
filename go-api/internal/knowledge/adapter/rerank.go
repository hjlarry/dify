package adapter

import (
	"context"
	"encoding/json"
	"math"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type ModelResolver interface {
	Resolve(context.Context, provider.Scope, provider.Target) (provider.Model, error)
}
type RankClient interface {
	Rerank(context.Context, provider.Model, string, []string, *float64, *int) (provider.Object, error)
}

type Reranker struct {
	Resolver ModelResolver
	Client   RankClient
}

func modelFor(ctx context.Context, resolver ModelResolver, caller domain.Caller, kind string, selected *domain.Selection) (provider.Model, error) {
	if resolver == nil || caller.Tenant == "" {
		return provider.Model{}, provider.ErrInvalid
	}
	scope := provider.Scope{Tenant: caller.Tenant}
	if caller.Role == "account" {
		scope.Account = caller.User
	}
	target := provider.Target{Type: kind}
	if selected != nil {
		id, err := provider.ParseID(selected.Provider)
		if err != nil {
			return provider.Model{}, err
		}
		target.Provider, target.Model = id, selected.Model
		if !target.Valid() {
			return provider.Model{}, provider.ErrInvalid
		}
	}
	m, err := resolver.Resolve(ctx, scope, target)
	if err != nil {
		return provider.Model{}, err
	}
	if m.Tenant != scope.Tenant || m.Type != kind || m.Name == "" || m.ID.Check(m.Identifier) != nil || selected != nil && (m.Name != target.Model || m.ID != target.Provider) {
		return provider.Model{}, provider.ErrPluginIdentity
	}
	m.App, m.User = caller.App, caller.User
	return m, nil
}

func (r Reranker) Rank(ctx context.Context, q domain.RerankRequest) (domain.Ranking, error) {
	if !q.Caller.Valid() {
		return domain.Ranking{}, provider.ErrInvalid
	}
	return r.RankDataset(ctx, q)
}

// Hit testing has an authenticated dataset scope without a workflow app.
func (r Reranker) RankDataset(ctx context.Context, q domain.RerankRequest) (domain.Ranking, error) {
	var result domain.Ranking
	if len(q.Documents) == 0 || q.TopN <= 0 || r.Client == nil || q.Query == "" || q.Threshold != nil && (math.IsInf(*q.Threshold, 0) || math.IsNaN(*q.Threshold)) {
		return result, provider.ErrInvalid
	}
	m, err := modelFor(ctx, r.Resolver, q.Caller, "rerank", q.Model)
	if err != nil {
		return result, err
	}
	n := min(q.TopN, len(q.Documents))
	raw, err := r.Client.Rerank(ctx, m, q.Query, q.Documents, q.Threshold, &n)
	if err != nil {
		return result, err
	}
	b, err := json.Marshal(raw)
	var response struct {
		Docs []struct {
			Index *int
			Score *float64
		}
	}
	if err != nil || json.Unmarshal(b, &response) != nil || response.Docs == nil {
		return result, provider.ErrProtocol
	}
	seen := map[int]bool{}
	for _, row := range response.Docs {
		if row.Index == nil || row.Score == nil || *row.Index < 0 || *row.Index >= len(q.Documents) || seen[*row.Index] {
			return domain.Ranking{}, provider.ErrProtocol
		}
		seen[*row.Index] = true
		result.Docs = append(result.Docs, domain.Score{Index: *row.Index, Score: *row.Score})
	}
	result.Model = domain.Selection{Provider: m.ID.String(), Model: m.Name}
	return result, nil
}
