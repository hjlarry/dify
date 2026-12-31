package repo

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"maps"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Vault encrypts only the provider's secret-input fields. Other fields, such
// as endpoint, organization and model type, retain their original JSON types.
type Vault struct {
	Pool *pgxpool.Pool
	Keys crypto.CredentialKeys
}

func (v Vault) public(ctx context.Context, tenant string) (string, error) {
	if uuid.Validate(tenant) != nil {
		return "", domain.ErrCredentials
	}
	pem, err := sqlc.New(v.Pool).TenantPublicKey(ctx, tenant)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || pem == "" {
		return "", domain.ErrCredentials
	}
	return pem, nil
}

func (v Vault) Encrypt(ctx context.Context, tenant string, c domain.Credentials, secrets []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c == nil {
		return "", domain.ErrInvalid
	}
	out := maps.Clone(c)
	var public *rsa.PublicKey
	for _, name := range secrets {
		raw, ok := c[name]
		if !ok || raw == nil {
			continue
		}
		plain, ok := raw.(string)
		if !ok || plain == domain.Hidden {
			return "", domain.ErrInvalid
		}
		if public == nil {
			pem, err := v.public(ctx, tenant)
			if err != nil {
				return "", err
			}
			public, err = crypto.ParseRSAPublicKeyPEM([]byte(pem))
			if err != nil {
				return "", domain.ErrCredentials
			}
		}
		encoded, err := crypto.EncryptTokenHybrid(plain, public)
		if err != nil {
			return "", domain.ErrCredentials
		}
		out[name] = encoded
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", domain.ErrInvalid
	}
	return string(b), nil
}

func (v Vault) Decrypt(ctx context.Context, tenant, raw string, secrets []string) (domain.Credentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := domain.ParseCredentials(raw)
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && raw[0] != '{' && c["openai_api_key"] != nil {
		secrets = append([]string{"openai_api_key"}, secrets...)
	}
	var private *rsa.PrivateKey
	seen := map[string]bool{}
	for _, name := range secrets {
		token, ok := c[name]
		if !ok || token == nil || token == "" || seen[name] {
			continue
		}
		seen[name] = true
		encrypted, ok := token.(string)
		if !ok {
			return nil, domain.ErrCredentials
		}
		if private == nil {
			pem, err := v.public(ctx, tenant)
			if err != nil {
				return nil, err
			}
			private, err = v.Keys.Load(ctx, tenant, false, pem)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				return nil, domain.ErrCredentials
			}
		}
		clear, err := crypto.DecryptToken(encrypted, private)
		if err != nil {
			return nil, domain.ErrCredentials
		}
		c[name] = clear
	}
	return c, nil
}
