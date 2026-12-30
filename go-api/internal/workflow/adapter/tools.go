package adapter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// ToolProviders resolves stored provider data exclusively within the run
// tenant. No destination, credential or credential schema comes from the DSL.
type ToolProviders struct {
	Sandbox     *Sandbox
	Resolver    usecase.ModelResolver
	Speech      provider.Speech
	Models      nodes.ModelClient
	Builtin     usecase.BuiltinTools
	Store       provider.ToolStore
	Vault       provider.Vault
	Files       nodes.FileLoader
	RenewMCP    func(context.Context, string, provider.MCPTool, string) (provider.MCPTool, error)
	MCPIdentity func(context.Context, domain.RunOwner, string) (string, error)
}

func (t ToolProviders) Resolve(ctx context.Context, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
	switch spec.Provider {
	case "builtin", "plugin":
		if spec.Provider == "builtin" {
			if local, ok := provider.BundledProvider(spec.ID); ok {
				return t.bundled(ctx, spec, local)
			}
		}
		return t.Builtin.Resolve(ctx, spec)
	case "api", "mcp":
		if t.Store == nil || t.Vault == nil || !t.Builtin.Owner.CanInvokeTool(t.Builtin.Message) {
			return nodes.ToolBinding{}, provider.ErrInvalid
		}
		if spec.Provider == "mcp" {
			return t.mcpBinding(ctx, spec)
		}
		owner := t.Builtin.Owner
		row, err := t.Store.APITool(ctx, owner.Tenant, spec.ID)
		if err != nil {
			return nodes.ToolBinding{}, err
		}
		creds, err := t.Vault.Decrypt(ctx, owner.Tenant, row.Credentials, []string{"api_key_value"})
		if err != nil {
			return nodes.ToolBinding{}, err
		}
		return apiBinding(row.Tools, spec.Name, creds, t.Files)
	default:
		return nodes.ToolBinding{}, provider.ErrMissing
	}
}

func apiToolClient() *http.Client {
	return outbound.NewRequestClient(outbound.Timeouts{Connect: 10 * time.Second, Read: 60 * time.Second, Write: 60 * time.Second, Total: 90 * time.Second})
}

func toolRequestError(ctx context.Context, err error, changed bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, outbound.ErrDestination) {
		return &engine.NodeError{Type: "ToolInvokeError", Message: "Tool destination is not permitted"}
	}
	return &engine.NodeError{Type: "ToolInvokeError", Message: "Tool request failed", Uncertain: changed}
}

func toolStatusError(code int) error {
	return &engine.NodeError{Type: "ToolInvokeError", Message: fmt.Sprintf("Request failed with status code %d", code)}
}
