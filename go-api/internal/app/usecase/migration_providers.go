package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func decodeTool(row migration.Resource, dst any) error {
	raw, err := json.Marshal(row)
	if err != nil || json.Unmarshal(raw, dst) != nil {
		return errors.New("invalid migration tool fields")
	}
	return nil
}

type migrationTool struct {
	Labels  []string          `json:"labels"`
	Privacy string            `json:"privacy_policy"`
	Icon    map[string]string `json:"icon"`
}

func (t migrationTool) icon(content, background string) string {
	if t.Icon == nil {
		t.Icon = map[string]string{"content": content, "background": background}
	}
	b, _ := json.Marshal(t.Icon)
	return string(b)
}

func migrationWorkflowTool(row migration.Resource) (provider.StoredProvider, error) {
	var data struct {
		migrationTool
		Parameters []provider.Object `json:"parameters"`
	}
	if err := decodeTool(row, &data); err != nil {
		return provider.StoredProvider{}, err
	}
	if data.Parameters == nil {
		data.Parameters = []provider.Object{}
	}
	raw, err := json.Marshal(data.Parameters)
	if err != nil {
		return provider.StoredProvider{}, err
	}
	name := strField(row, "name")
	return provider.StoredProvider{Name: name, Label: cmp.Or(strField(row, "label"), name), Description: strField(row, "description"),
		Icon: data.icon("🤖", "#FFEAD5"), Labels: data.Labels, Workflow: provider.WorkflowTool{Privacy: data.Privacy, Parameters: string(raw)}}, nil
}

func (m *migrationImport) api(ctx context.Context, row migration.Resource, refs migration.References) error {
	sc := m.scope()
	name, schema := strings.TrimSpace(strField(row, "provider_name")), strField(row, "schema")
	if name == "" || schema == "" {
		return errors.New("missing provider_name or schema")
	}
	existing, err := m.tools.Store.CustomAPI(ctx, sc.Tenant, name)
	if err != nil && !errors.Is(err, provider.ErrMissing) {
		return err
	}
	action, err := m.options.Action(migration.API, name, existing.ID)
	if err != nil {
		return err
	}
	if action != "skipped" {
		var data struct {
			migrationTool
			Credentials provider.Credentials `json:"credentials"`
			Disclaimer  string               `json:"custom_disclaimer"`
		}
		if err := decodeTool(row, &data); err != nil {
			return err
		}
		if len(data.Credentials) == 0 {
			data.Credentials = provider.Credentials{"auth_type": "none"}
		}
		p := provider.StoredProvider{Name: name, Icon: data.icon("tool", "#FEF7C3"), Labels: data.Labels,
			API: provider.APITool{Schema: schema, Privacy: &data.Privacy, Disclaimer: data.Disclaimer}}
		if err := m.tools.SaveAPI(ctx, sc, p, existing.Name, data.Credentials, ""); err != nil {
			return errors.New("cannot save API provider, check schema and credentials")
		}
		existing, err = m.tools.Store.CustomAPI(ctx, sc.Tenant, name)
		if err != nil {
			return err
		}
	}
	m.result.Map(migration.API, name, existing.ID, strField(row, "id"))
	m.result.Map(migration.API, name, existing.ID, refs.API[name]...)
	m.result.Report.Add(migration.API, name, action, "")
	return nil
}

func (m *migrationImport) mcp(ctx context.Context, row migration.Resource) error {
	sc := m.scope()
	name, server, id := strField(row, "name"), strField(row, "server_identifier"), strField(row, "id")
	if name == "" || server == "" {
		return errors.New("missing name or server_identifier")
	}
	lookup := ""
	if m.options.IDStrategy == "preserve-id" {
		lookup = id
	}
	dest, err := m.apps.Apps.MigrationMCPID(ctx, sc.Tenant, server, lookup)
	if err != nil {
		return err
	}
	action, err := m.options.Action(migration.MCP, name, dest)
	if err != nil {
		return err
	}
	if action != "skipped" {
		var data struct {
			Settings struct {
				Timeout     float64 `json:"timeout"`
				ReadTimeout float64 `json:"sse_read_timeout"`
			} `json:"configuration"`
			Headers map[string]string            `json:"headers"`
			Auth    *providers.MCPAuthentication `json:"authentication"`
			Tools   []provider.Object            `json:"tools"`
		}
		data.Settings.Timeout, data.Settings.ReadTimeout = 30, 300
		if err := decodeTool(row, &data); err != nil {
			return err
		}
		settings := providers.MCPSettings{
			Name: name, Server: server, Address: strField(row, "server_url"), Icon: strField(row, "icon"),
			IconType: cmp.Or(strField(row, "icon_type"), "emoji"), Background: strField(row, "icon_background"),
			Timeout: data.Settings.Timeout, ReadTimeout: data.Settings.ReadTimeout, Headers: data.Headers, Auth: data.Auth,
		}
		if settings.Address == "" {
			return errors.New("missing server_url")
		}
		dest, err = m.tools.RestoreMCP(ctx, sc, dest, settings, data.Tools)
		if err != nil {
			return errors.New("cannot restore MCP provider, check address, icon and private settings")
		}
	}
	m.result.Map(migration.MCP, name, dest, id)
	m.result.Report.Add(migration.MCP, dest, action, "")
	return nil
}
