// Package migration describes the v1 JSON transfer between Dify installations.
package migration

import (
	"encoding/json"
	"errors"
	"fmt"
)

type Options struct {
	CreateToken bool   `json:"create_app_api_token_on_import"`
	IDStrategy  string `json:"id_strategy"`
	Conflict    string `json:"conflict_strategy"`
}

func (o *Options) Defaults() error {
	if o.IDStrategy == "" {
		o.IDStrategy = "preserve-id"
	}
	if o.Conflict == "" {
		o.Conflict = "fail"
	}
	if o.IDStrategy != "preserve-id" && o.IDStrategy != "generate-new-id" {
		return errors.New("expected preserve-id or generate-new-id")
	}
	switch o.Conflict {
	case "fail", "skip", "update":
		return nil
	}
	return errors.New("expected fail, skip or update")
}

type Workspace struct {
	Mode string `json:"mode,omitempty"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Apps struct {
	Modes []string `json:"modes"`
	IDs   []string `json:"ids"`
	All   bool     `json:"all"`
}

type Tools struct {
	API      []string `json:"api_tools"`
	Workflow []string `json:"workflow_tools"`
	MCP      []string `json:"mcp_tools"`
}

type Selection struct {
	Source     Workspace `json:"source_tenant"`
	Apps       Apps      `json:"apps"`
	References bool      `json:"include_referenced_tools"`
	Additional Tools     `json:"additional_tools"`
	Secrets    bool      `json:"include_secrets"`
	Import     Options   `json:"import_options"`
}

func Template() Selection {
	return Selection{
		Source:     Workspace{Mode: "single", Name: "admin's Workspace"},
		Apps:       Apps{Modes: []string{"workflow", "advanced-chat"}, IDs: []string{}, All: true},
		References: true,
		Additional: Tools{API: []string{}, Workflow: []string{}, MCP: []string{}},
		Import:     Options{IDStrategy: "preserve-id", Conflict: "fail"},
	}
}

// Read both the nested scripted config and the earlier flat option names.
// Populate legacy values first so explicit empty lists and false can override.
func ParseSelection(b []byte) (Selection, error) {
	var old struct {
		Tenant   string   `json:"tenant_name"`
		Apps     []string `json:"workflows"`
		All      bool     `json:"export_all_workflows"`
		API      []string `json:"tools"`
		Workflow []string `json:"workflow_tools"`
		MCP      []string `json:"mcp_tools"`
	}
	if err := json.Unmarshal(b, &old); err != nil {
		return Selection{}, fmt.Errorf("invalid export config: %w", err)
	}
	v := Selection{References: true, Apps: Apps{IDs: old.Apps, All: old.All}, Additional: Tools{API: old.API, Workflow: old.Workflow, MCP: old.MCP}}
	if err := json.Unmarshal(b, &v); err != nil {
		return Selection{}, fmt.Errorf("invalid export config: %w", err)
	}
	if v.Source == (Workspace{}) {
		v.Source.Name = old.Tenant
	}
	if v.Source.Mode != "" && v.Source.Mode != "single" {
		return Selection{}, errors.New("expected single workspace export")
	}
	if v.Source.Name == "" {
		return Selection{}, errors.New("export config must include source_tenant.name")
	}
	for _, m := range v.Apps.Modes {
		if m != "workflow" && m != "advanced-chat" {
			return Selection{}, fmt.Errorf("unsupported export mode %q", m)
		}
	}
	if err := v.Import.Defaults(); err != nil {
		return Selection{}, err
	}
	return v, nil
}
