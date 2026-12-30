package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func (a API) RegisterEnterprise(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /inner/api/enterprise/model-credentials/activate", guard(a.innerActivate))
	mux.HandleFunc("POST /inner/api/enterprise/credentials/resolve", guard(a.innerResolve))
}

func innerUUID(b *httpserver.OpenBody, name string) string {
	raw, ok := b.Take(name, true)
	if !ok {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		b.Reject(name, "uuid_type", "UUID input should be a string, bytes or UUID object")
		return ""
	}
	id, err := uuid.Parse(s)
	if err != nil {
		b.Reject(name, "uuid_parsing", "Input should be a valid UUID")
		return ""
	}
	return id.String()
}

func innerName(b *httpserver.OpenBody, key string) string {
	s := b.String(key, true, 255)
	if s == nil {
		return ""
	}
	if *s == "" {
		b.Reject(key, "string_too_short", "String should have at least 1 character")
	}
	return *s
}

func innerTarget(b *httpserver.OpenBody) domain.Target {
	var t domain.Target
	raw, ok := b.Take("target", true)
	if !ok {
		return t
	}
	fields, ok := raw.(map[string]any)
	if !ok {
		b.Reject("target", "model_attributes_type", "Input should be a valid dictionary or object to extract fields from")
		return t
	}
	scope, present := fields["scope"]
	delete(fields, "scope")
	if !present {
		b.Reject("target", "union_tag_not_found", "Unable to extract tag using discriminator 'scope'")
		return t
	}
	if scope != "model" && scope != "provider" {
		b.Reject("target", "union_tag_invalid", "Expected 'provider' or 'model' for discriminator 'scope'")
		return t
	}
	b.StrictObject([]any{"target", scope}, fields, func(c *httpserver.OpenBody) {
		if scope == "model" {
			if v := c.String("model_type", true, 0); v != nil {
				t.Type = *v
				if !domain.ValidType(*v) {
					c.Reject("model_type", "enum", "Input should be 'llm', 'text-embedding', 'rerank', 'speech2text', 'moderation' or 'tts'")
				}
			}
			t.Model = innerName(c, "model")
		}
	})
	return t
}

func (a API) innerActivate(w http.ResponseWriter, r *http.Request) {
	b, ok := httpserver.ReadModel(w, r, "EnterpriseModelCredentialActivatePayload", bodyLimit)
	if !ok {
		return
	}
	tenant := innerUUID(b, "tenant_id")
	provider := innerName(b, "provider")
	credential := innerUUID(b, "credential_id")
	target := innerTarget(b)
	if !b.ValidStrictModel(w) {
		return
	}
	err := a.Service.ActivateForEnterprise(r.Context(), tenant, provider, credential, target)
	switch {
	case err == nil:
		httpserver.WriteJSON(w, 200, object{"credential_id": credential})
	case errors.Is(err, domain.ErrMissing), errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrCredentialMissing):
		httpserver.WriteError(w, 404, "not_found", "Model provider or credential not found in the requested workspace.")
	case errors.Is(err, domain.ErrCredentialChanged):
		httpserver.WriteError(w, 409, "conflict", "Another request initialized this model credential target. Retry the activation.")
	default:
		failure(w, err)
	}
}

func (a API) innerResolve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, ok := httpserver.ReadModel(w, r, "InnerRuntimeCredentialsResolvePayload", bodyLimit)
	if !ok {
		return
	}
	tenant := b.String("tenant_id", true, 0)
	raw, exists := b.Take("credentials", false)
	items, ok := raw.([]any)
	if exists && !ok {
		b.Reject("credentials", "list_type", "Input should be a valid list")
	}
	refs := make([]usecase.RuntimeCredential, len(items))
	for i, item := range items {
		path := []any{"credentials", i}
		fields, ok := item.(map[string]any)
		if !ok {
			b.RejectAt(path, "model_type", "Input should be a valid dictionary or instance of InnerRuntimeCredentialResolveItem")
			continue
		}
		b.StrictObject(path, fields, func(c *httpserver.OpenBody) {
			if v := c.String("credential_id", true, 0); v != nil {
				refs[i].ID = *v
			}
			if v := c.String("provider", true, 0); v != nil {
				refs[i].Provider = *v
			}
			if v := c.String("kind", true, 0); v != nil {
				refs[i].Kind = *v
			}
		})
	}
	if !b.ValidStrictModel(w) {
		return
	}
	resolved, err := a.Service.ResolveRuntimeCredentials(r.Context(), *tenant, refs)
	var rejected *identity.Rejection
	if errors.As(err, &rejected) {
		httpserver.WriteJSON(w, rejected.Status, object{"message": rejected.Message})
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, object{"credentials": resolved})
}
