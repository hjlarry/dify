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
		"identity":           Object{"icon": "picture & face.png", "label": Object{"en_US": "Search"}, "description": Object{"en_US": "Description"}},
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

func TestToolLogIcons(t *testing.T) {
	s := Service{Daemon: candidateDaemon{}, Auth: &accounts.Console{}}
	s.Auth.Config.ConsoleAPIURL = "https://console.example/"
	refs := []domain.ToolRef{{Kind: "builtin", ID: "time"}, {Kind: "plugin", ID: "sample/pkg/search"}, {Kind: "builtin", ID: "sample/pkg/search"}, {Kind: "dataset-retrieval", ID: "private"}, {Kind: "plugin", ID: "deleted"}}
	icons, err := s.ToolLogIcons(t.Context(), "tenant", append(refs, refs...))
	base := "https://console.example/console/api/workspaces/current/"
	if err != nil || len(icons) != len(refs) || icons[refs[0]] != base+"tool-provider/builtin/time/icon" ||
		icons[refs[1]] != base+"plugin/icon?tenant_id=tenant&filename=picture+%26+face.png" || icons[refs[1]] != icons[refs[2]] || icons[refs[3]] != "" {
		t.Fatal(err, icons)
	}
	if icon, ok := icons[refs[4]].(Object); !ok || icon["content"] != "😁" {
		t.Fatal(icons)
	}
}
