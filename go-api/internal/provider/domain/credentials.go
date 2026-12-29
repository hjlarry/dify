package domain

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const Hidden = "[__HIDDEN__]"

var (
	ErrCredentialType    = errors.New("unsupported credential type for this tool")
	ErrCredentials       = errors.New("provider credentials unavailable")
	ErrInvalid           = identity.Reject(400, "invalid_param", "Invalid provider parameters.")
	ErrMissing           = identity.Reject(404, "not_found", "Provider or model not found.")
	ErrForbidden         = identity.Reject(403, "forbidden", "You do not have permission to manage model providers.")
	ErrCredentialMissing = identity.Reject(404, "not_found", "Credential not found.")
	ErrCredentialChanged = identity.Reject(409, "conflict", "This credential has changed. Refresh and try again.")
)

type Credentials map[string]any

type Vault interface {
	Encrypt(context.Context, string, Credentials, []string) (string, error)
	Decrypt(context.Context, string, string, []string) (Credentials, error)
}

// ParseCredentials also accepts the historical single encrypted OpenAI field.
func ParseCredentials(raw string) (Credentials, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Credentials{}, nil
	}
	if !strings.HasPrefix(raw, "{") {
		return Credentials{"openai_api_key": raw}, nil
	}
	var c Credentials
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if !json.Valid([]byte(raw)) || dec.Decode(&c) != nil || c == nil {
		return nil, ErrCredentials
	}
	return c, nil
}

func (c Credentials) Masked(secrets []string) Credentials {
	masked := maps.Clone(c)
	for _, key := range secrets {
		value, ok := c[key].(string)
		if !ok || value == "" {
			continue
		}
		runes := []rune(value)
		masked[key] = strings.Repeat("*", 20)
		if len(runes) > 8 {
			masked[key] = string(runes[:6]) + strings.Repeat("*", 12) + string(runes[len(runes)-2:])
		}
	}
	return masked
}

// Restore only schema-declared secret fields. No mask is a valid new value.
func (c Credentials) Restore(previous Credentials, secrets []string) (Credentials, error) {
	result := maps.Clone(c)
	for _, key := range secrets {
		v, exists := c[key]
		if !exists || v == nil {
			continue
		}
		raw, ok := v.(string)
		if !ok {
			return nil, ErrInvalid
		}
		if raw == Hidden {
			old, exists := previous[key].(string)
			if !exists {
				return nil, ErrInvalid
			}
			result[key] = old
		}
	}
	return result, nil
}
