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

func (c Console) innerJoinMember(w http.ResponseWriter, r *http.Request) {
	b, ok := httpserver.ReadModel(w, r, "WorkspaceMemberPayload", bodyLimit)
	if !ok {
		return
	}
	tenant := b.String("workspace_id", true, 0)
	account := b.String("account_id", true, 0)
	email := b.String("email", true, 0)
	role := b.StringDefault("role", "normal", 0)
	b.BoolDefault("current", false) // The legacy endpoint validates but ignores current.
	operator := b.String("operator_account_id", false, 0)
	if !b.ValidModel(w) {
		return
	}
	input := domain.InnerMember{Tenant: *tenant, Account: *account, Email: *email, Role: role}
	if operator != nil {
		input.Operator = *operator
	}
	err := c.Auth.JoinWorkspaceMember(r.Context(), input)
	var rejection *domain.Rejection
	switch {
	case errors.Is(err, domain.ErrNoWorkspace):
		httpserver.WriteJSON(w, 404, map[string]string{"message": "workspace not found."})
	case errors.Is(err, domain.ErrAccountMissing):
		httpserver.WriteJSON(w, 404, map[string]string{"message": "account not found."})
	case errors.As(err, &rejection) && rejection.Code == "invalid_role":
		httpserver.WriteJSON(w, 400, map[string]string{"message": rejection.Message})
	case err != nil:
		WriteError(w, err)
	default:
		httpserver.WriteJSON(w, 200, map[string]any{"message": "enterprise workspace member joined.", "member": map[string]string{"workspace_id": *tenant, "account_id": *account, "role": role}})
	}
}
