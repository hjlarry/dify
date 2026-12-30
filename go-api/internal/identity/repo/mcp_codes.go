package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Sessions) SaveMCPCode(ctx context.Context, code string, payload domain.MCPAuthorizationCode) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, s.prefix+"authorization_server:code:"+mcpDigest(code), body, time.Minute).Err()
}
