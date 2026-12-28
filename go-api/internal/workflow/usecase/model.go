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
		model.User, model.App, model.Conversation = owner.User, owner.App, owner.Conversation
		model.Message = message
		model.CreatedBy, model.AppType = "app", owner.Mode
		if owner.Mode == "advanced-chat" {
			model.AppType = "chatflow"
		}
		return model, nil
	}
}
