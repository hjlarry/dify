package domain

import (
	"context"
	"maps"
	"strings"
	"time"
)

type ToolProvider struct {
	ID          ID
	Identifier  string
	Declaration Object
}

func (p ToolProvider) Schema(kind string) []any {
	source := p.Declaration
	key := "credentials_schema"
	if kind == "oauth2" || kind == "client" {
		source, _ = source["oauth_schema"].(Object)
		if kind == "client" {
			key = "client_schema"
		}
	}
	raw, _ := source[key].([]any)
	return raw
}

func (p ToolProvider) Fields(kind string) ([]Field, error) {
	if kind != "api-key" && kind != "oauth2" && kind != "client" {
		return nil, ErrCredentials
	}
	fields, err := providerFields(p.Schema(kind))
	if err == nil && len(fields) == 0 && kind != "client" {
		return nil, ErrCredentials
	}
	return fields, err
}

func providerFields(schema []any) ([]Field, error) {
	var fields []Field
	seen := map[string]bool{}
	for _, v := range schema {
		m, _ := v.(Object)
		name, _ := m["name"].(string)
		typ, _ := m["type"].(string)
		if name == "" || typ == "" || seen[name] {
			return nil, ErrProtocol
		}
		seen[name] = true
		fields = append(fields, Field{Key: name, Secret: typ == "secret-input", Required: m["required"] == true, Default: m["default"]})
	}
	return fields, nil
}
func (p ToolProvider) Tool(name string) (Object, error) {
	tools, _ := p.Declaration["tools"].([]any)
	for _, raw := range tools {
		item, _ := raw.(Object)
		identity, _ := item["identity"].(Object)
		if name != "" && identity["name"] == name {
			return item, nil
		}
	}
	return nil, ErrMissing
}

func (t ID) ToolNames() []string {
	if short, err := ToolID(t.Name); err == nil && short == t {
		return []string{t.String(), t.Name}
	}
	return []string{t.String()}
}

type ToolCatalog interface {
	ToolProviders(context.Context, string) ([]ToolProvider, error)
	RefreshOAuth(ctx context.Context, d Dispatch, redirect string, client Credentials) (OAuthGrant, error)
	RevokeOAuth(ctx context.Context, d Dispatch, client Credentials) (CredentialCheck, error)
	ToolProvider(context.Context, string, ID) (ToolProvider, error)
	ValidateTool(context.Context, Dispatch) error
	CheckTool(context.Context, Dispatch) (CredentialCheck, error)
}

type CredentialCheck struct {
	Reason    *string `json:"reason_code"`
	Retryable bool    `json:"retryable"`
	Status    string  `json:"status"`
}

type ToolCredential struct {
	ID, Provider, Name, Owner, Visibility, Kind string
	ExpiresAt                                   int64
	Default                                     bool
	Members                                     []string
	Sealed                                      string `json:"-"`
}

type APITool struct {
	Privacy                                      *string
	Disclaimer                                   string
	Name, Schema, SchemaType, Tools, Description string
	Credentials                                  string `json:"-"`
}
type MCPChallenge struct{ Authenticate string }

func (*MCPChallenge) Error() string { return "MCP server requires authorization" }

type MCPTool struct {
	URLHash                       string
	Revision                      int64
	ID, Name, Server, Tools, Mode string
	Authed                        bool
	Timeout, ReadTimeout          float64
	URL, Credentials, Headers     string `json:"-"`
}
type WorkflowTool struct {
	// ImportID is allocated by the package planner before any child is published.
	ImportID                                       string `json:"-"`
	Privacy                                        string
	Synced                                         bool
	App, Workflow, Name, Parameters, Version, Kind string
	Description                                    string `json:"-"`
	Graph, Features, Environment                   string `json:"-"`
}

func (r ToolCredential) NeedsRefresh() bool {
	return r.ExpiresAt != -1 && r.ExpiresAt < time.Now().Unix()+60
}

type RefreshToolFunc func(context.Context, ToolCredential) (string, int64, error)

// StoredProvider holds the non-plugin workspace tool declarations used by
// the editor. Never serialize rows containing credentials, graphs or URLs.
type StoredProvider struct {
	ID, Author, Name, Label, Description, Icon string
	Labels                                     []string
	API                                        APITool      `json:"-"`
	Workflow                                   WorkflowTool `json:"-"`
	MCP                                        MCPTool      `json:"-"`
	UpdatedAt                                  int64
	UploadedIcon                               bool
}

type ToolRef struct{ Kind, ID string }
type StoredIcon struct {
	Value    string
	Uploaded bool
}

type ToolStore interface {
	LogToolIcons(context.Context, string, []ToolRef) (map[ToolRef]StoredIcon, error)
	MCPConfiguration(context.Context, string, string) (StoredProvider, error)
	SaveMCPConfiguration(context.Context, Scope, StoredProvider) (string, error)
	SaveMCPAuthorization(context.Context, string, MCPTool) (int64, error)
	WithMCPRefresh(context.Context, string, string, func(context.Context) error) error
	SaveMCPAttempt(context.Context, string, MCPAttempt) error
	TakeMCPAttempt(context.Context, string) (MCPAttempt, error)
	RemoveMCPConfiguration(context.Context, Scope, string) error
	CustomAPI(ctx context.Context, tenant, name string) (StoredProvider, error)
	SaveAPI(ctx context.Context, sc Scope, row StoredProvider, previous *StoredProvider) error
	RemoveAPI(ctx context.Context, sc Scope, name string) error
	PublishedTool(ctx context.Context, tenant, tool, app string) (StoredProvider, error)
	PublishTool(ctx context.Context, sc Scope, record StoredProvider, check func(StoredProvider) error) (string, error)
	UnpublishTool(ctx context.Context, sc Scope, tool string) error
	StartToolModel(ctx context.Context, request LLMRequest, kind, name string, tokens int) (string, error)
	FinishToolModel(ctx context.Context, tenant, id string, result ModelResult) error
	PublicToolDeclarations(context.Context, string) ([]ToolDeclarations, error)
	StoredProviders(context.Context, string, string) ([]StoredProvider, error)
	ToolDefaults(context.Context, Scope, []ID) (map[ID]ToolCredential, error)
	RefreshTool(ctx context.Context, sc Scope, id ID, credential string, refresh RefreshToolFunc) (ToolCredential, error)
	SystemToolOAuth(context.Context, ID) (Credentials, error)
	ToolOAuthClient(context.Context, string, ID) (string, bool, error)
	ToolCredentials(ctx context.Context, sc Scope, id ID, credential string) ([]ToolCredential, error)
	EditTool(ctx context.Context, sc Scope, e Edit, visibility string) (string, error)
	APITool(context.Context, string, string) (APITool, error)
	MCPTool(context.Context, string, string) (MCPTool, error)
	WorkflowTool(context.Context, string, string) (WorkflowTool, error)
}

func (c Credentials) MaskTool(secrets []string) Credentials { return c.maskEdges(secrets, 6) }

func (c Credentials) maskEdges(secrets []string, limit int) Credentials {
	out := maps.Clone(c)
	for _, key := range secrets {
		v, ok := out[key].(string)
		if !ok {
			continue
		}
		r := []rune(v)
		if len(r) > limit {
			out[key] = string(r[:2]) + strings.Repeat("*", len(r)-4) + string(r[len(r)-2:])
		} else {
			out[key] = strings.Repeat("*", len(r))
		}
	}
	return out
}
