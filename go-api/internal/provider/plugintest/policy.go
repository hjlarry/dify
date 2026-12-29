package plugintest

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

type CredentialPolicy struct {
	commercial.CommunityPorts
	Check func(id, provider string, kind commercial.CredentialType) error
}

func (p CredentialPolicy) CheckCredentialPolicy(ctx context.Context, id, provider string, kind commercial.CredentialType) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.Check(id, provider, kind)
}
