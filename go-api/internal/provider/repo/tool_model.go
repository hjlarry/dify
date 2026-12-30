package repo

import (
	"context"
	"encoding/json"
	"math"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The initial record survives model failures. Never hold a transaction over a remote invocation.
func (s *Store) StartToolModel(ctx context.Context, request domain.LLMRequest, kind, name string, tokens int) (string, error) {
	if uuid.Validate(request.Tenant) != nil || uuid.Validate(request.User) != nil || request.ID.Check(request.Identifier) != nil || (kind != "plugin" && kind != "builtin") || name == "" || tokens < 0 || tokens > math.MaxInt32 {
		return "", domain.ErrInvalid
	}
	parameters, err := json.Marshal(request.Parameters)
	if err != nil {
		return "", err
	}
	messages, err := json.Marshal(request.Messages)
	if err != nil {
		return "", err
	}
	return sqlc.New(s.Pool).StartToolModel(ctx, sqlc.StartToolModelParams{
		Tenant: request.Tenant, Actor: request.User, Provider: request.ID.String(), ToolType: kind, ToolName: name,
		ModelParameters: string(parameters), PromptMessages: string(messages), PromptTokens: int32(tokens),
	})
}

func (s *Store) FinishToolModel(ctx context.Context, tenant, id string, result domain.ModelResult) error {
	if uuid.Validate(tenant) != nil || uuid.Validate(id) != nil {
		return domain.ErrInvalid
	}
	usage, err := json.Marshal(result.Usage)
	if err != nil {
		return err
	}
	n, err := sqlc.New(s.Pool).FinishToolModel(ctx, sqlc.FinishToolModelParams{
		Tenant: tenant, ID: id, Response: result.Text, Usage: string(usage),
	})
	if err == nil && n != 1 {
		return domain.ErrInvalid
	}
	return err
}
