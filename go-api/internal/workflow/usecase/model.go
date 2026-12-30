package usecase

import (
	"context"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type ModelResolver interface {
	Resolve(context.Context, provider.Scope, provider.Target) (provider.Model, error)
}

// ProviderScope never interprets an end-user id as a workspace account.
func ProviderScope(owner domain.RunOwner) provider.Scope {
	scope := provider.Scope{Tenant: owner.Tenant}
	if owner.Role == "account" {
		scope.Account = owner.User
	}
	return scope
}

func BindModel(owner domain.RunOwner, resolver ModelResolver) func(context.Context, provider.Target) (provider.Model, error) {
	return BindMessageModel(owner, "", resolver)
}

// BindMessageModel also permits a standalone agent owner with an admitted
// message. No end-user ID is used as a workspace credential selector.
func BindMessageModel(owner domain.RunOwner, message string, resolver ModelResolver) func(context.Context, provider.Target) (provider.Model, error) {
	return func(ctx context.Context, target provider.Target) (provider.Model, error) {
		if resolver == nil || !owner.ToolOwner(message) || !target.Valid() {
			return provider.Model{}, provider.ErrInvalid
		}
		model, err := resolver.Resolve(ctx, ProviderScope(owner), target)
		if err != nil {
			return provider.Model{}, err
		}
		if model.Tenant != owner.Tenant || model.ID != target.Provider || model.Type != target.Type || model.Name != target.Model {
			return provider.Model{}, provider.ErrPluginIdentity
		}
		return bindModelOwner(owner, message, "app", model), nil
	}
}

// DefaultToolModel binds a workspace default to the admitted run, without allowing
// a tool parameter to select a model, a workspace account or an app identity.
func DefaultToolModel(ctx context.Context, owner domain.RunOwner, message, typ string, resolver ModelResolver) (provider.Model, error) {
	if resolver == nil || !owner.CanInvokeTool(message) {
		return provider.Model{}, provider.ErrInvalid
	}
	model, err := resolver.Resolve(ctx, ProviderScope(owner), provider.Target{Type: typ})
	if err != nil {
		return provider.Model{}, err
	}
	if model.Tenant != owner.Tenant || model.Type != typ || model.Name == "" || model.ID.Check(model.Identifier) != nil {
		return provider.Model{}, provider.ErrPluginIdentity
	}
	return bindModelOwner(owner, message, "tool", model), nil
}

func bindModelOwner(owner domain.RunOwner, message, createdBy string, model provider.Model) provider.Model {
	model.User, model.App, model.Conversation = owner.User, owner.App, owner.Conversation
	model.Message = message
	model.CreatedBy, model.AppType = createdBy, owner.Mode
	if owner.PluginTool() {
		model.AppType = "unknown"
	}
	if owner.Mode == "advanced-chat" {
		model.AppType = "chatflow"
	}
	return model
}
