package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func optionalWorkspaceID(b *httpserver.OpenBody) string {
	raw, _ := b.Take("workspace_id", false)
	if raw == nil {
		return ""
	}
	value, ok := raw.(string)
	if !ok {
		b.Reject("workspace_id", "uuid_type", "UUID input should be a string, bytes or UUID object")
		return ""
	}
	id, err := uuid.Parse(value)
	if err != nil || uuid.Validate(value) != nil {
		b.Reject("workspace_id", "uuid_parsing", "Input should be a valid UUID")
		return ""
	}
	if id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		b.Reject("workspace_id", "uuid_version", "UUID version 4 expected")
		return ""
	}
	return id.String()
}

func (c Console) innerWorkspace(ownerless bool) http.HandlerFunc {
	model := "WorkspaceCreatePayload"
	if ownerless {
		model = "WorkspaceOwnerlessPayload"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := httpserver.ReadModel(w, r, model, bodyLimit)
		if !ok {
			return
		}
		name := b.String("name", true, 0)
		var owner *string
		var id string
		if !ownerless {
			owner = b.String("owner_email", true, 0)
			id = optionalWorkspaceID(b)
		}
		if !b.ValidModel(w) {
			return
		}
		result, err := c.Auth.ProvisionWorkspace(r.Context(), id, *name, owner)
		switch {
		case errors.Is(err, domain.ErrAccountMissing):
			httpserver.WriteJSON(w, 404, map[string]string{"message": "owner account not found."})
		case errors.Is(err, domain.ErrWorkspaceIDConflict):
			httpserver.WriteJSON(w, 409, map[string]string{"message": "workspace ID already exists."})
		case errors.Is(err, domain.ErrWorkspaceLimit):
			httpserver.WriteError(w, 400, "invalid_param", "")
		case err != nil:
			WriteError(w, err)
		default:
			tenant := map[string]any{"id": result.ID, "name": result.Name, "plan": result.Plan, "status": result.Status, "created_at": utcISO(result.Created), "updated_at": utcISO(result.Updated)}
			if ownerless {
				tenant["encrypt_public_key"] = result.PublicKey
				tenant["custom_config"] = map[string]any{}
			}
			httpserver.WriteJSON(w, 200, map[string]any{"message": "enterprise workspace created.", "tenant": tenant})
		}
	}
}
