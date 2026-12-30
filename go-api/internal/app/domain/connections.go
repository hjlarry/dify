package domain

import (
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"slices"
)

// ConnectionRequirements keeps independent selections separate, even when
// multiple nodes use the same provider. Only explicit reuse shares authority.
func (g PublishedGraph) ConnectionRequirements() ([]connection.Requirement, error) {
	reuse := map[string][]string{}
	for _, n := range g.Nodes {
		if n.Type != "custom-note" && n.Data["type"] == "tool" && n.Data["credential_source"] == "reuse_node" {
			root := text(n.Data["reuse_node_id"])
			reuse[root] = append(reuse[root], n.ID)
		}
	}
	reqs := []connection.Requirement{}
	for _, n := range g.Nodes {
		d := n.Data
		if n.Type == "custom-note" || d["type"] != "tool" || d["credential_source"] != "end_user" {
			continue
		}
		auth := obj(d["end_user_auth"])
		items, _ := auth["allowed_credential_types"].([]any)
		purpose, ok := auth["purpose"].(string)
		tool, hasTool := d["tool_name"].(string)
		id, err := provider.ToolID(text(d["provider_id"]))
		if err != nil || !ok || !hasTool || len(items) == 0 || validateTool(n.ID, d, false) != nil {
			return nil, connection.ErrConfiguration
		}
		r := connection.Requirement{Node: n.ID, Nodes: append([]string{n.ID}, reuse[n.ID]...), Provider: id.String(), Tool: tool, Purpose: purpose, Title: text(d["title"])}
		if r.Title == "" {
			r.Title = n.ID
		}
		for _, item := range items {
			r.Methods = append(r.Methods, text(item))
		}
		slices.Sort(r.Methods)
		if kind, ok := auth["oauth_client_type"].(string); ok {
			r.OAuthType = &kind
		}
		reqs = append(reqs, r)
	}
	return reqs, nil
}

type GuestPublication struct {
	Workflow, Mode string
	Graph          PublishedGraph
}

// Check published credential bindings as a whole. A malformed reuse edge
// cannot silently delegate a different tool provider's authorization.
func (g PublishedGraph) ValidateConnections() error {
	graph := Graph{nodes: map[string]map[string]any{}}
	for _, node := range g.Nodes {
		if node.Type == "custom-note" {
			continue
		}
		graph.nodes[node.ID] = node.Data
	}
	for id, data := range graph.nodes {
		if data["type"] != "tool" {
			continue
		}
		if validateTool(id, data, true) != nil || data["credential_source"] == "reuse_node" && graph.checkReuse(id, data) != nil {
			return connection.ErrConfiguration
		}
	}
	return nil
}

func (g PublishedGraph) SameRequirements(other PublishedGraph) bool {
	normalized := func(g PublishedGraph) (string, error) {
		reqs, err := g.ConnectionRequirements()
		if err != nil {
			return "", err
		}
		return (connection.Contract{Requirements: reqs}).Canonical()
	}
	a, err := normalized(g)
	if err != nil {
		return false
	}
	b, err := normalized(other)
	return err == nil && a == b
}
