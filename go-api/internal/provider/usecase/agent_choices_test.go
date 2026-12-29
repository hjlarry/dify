package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type candidateDaemon struct{ Daemon }

func (candidateDaemon) ToolProviders(context.Context, string) ([]domain.ToolProvider, error) {
	return []domain.ToolProvider{{ID: domain.ID{Plugin: "sample/pkg", Name: "search"}, Declaration: Object{
		"identity":           Object{"label": Object{"en_US": "Search"}, "description": Object{"en_US": "Description"}},
		"credentials_schema": "private", "tools": []Object{
			{"identity": Object{"name": "lookup", "label": Object{"en_US": "Look Up"}}, "parameters": "private"},
		},
	}}}, nil
}

func TestAgentToolCandidates(t *testing.T) {
	s := Service{Daemon: candidateDaemon{}, Auth: &accounts.Console{}}
	all, err := s.AgentToolCandidates(t.Context(), "tenant")
	if err != nil || len(all) < 7 || all[0]["id"] != "audio/*" {
		t.Fatal(err, all)
	}
	s.Auth.Config.ToolIncludes = []string{"audio", "sample/pkg/search"}
	s.Auth.Config.ToolExcludes = []string{"audio"}
	items, err := s.AgentToolCandidates(t.Context(), "tenant")
	if err != nil || len(items) != 2 {
		t.Fatal(err, items)
	}
	data, _ := json.Marshal(items)
	if items[0]["id"] != "sample/pkg/search/*" || items[0]["tools_count"] != 1 || items[0]["name"] != "Search" || items[1]["name"] != "lookup" || items[1]["description"] != "Look Up" || items[1]["plugin_id"] != "sample/pkg" || strings.Contains(string(data), "private") {
		t.Fatal(items)
	}
}
