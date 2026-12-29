package transport

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) policies(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	id := r.PathValue("policy_id")
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		id = parsed.String()
	}
	if err := c.Auth.CheckRoleManagement(ctx, sc, r.Method != http.MethodGet); err != nil {
		WriteError(w, err)
		return
	}
	lang := rbacLanguage(r)
	ee := c.Auth.Enterprise
	switch r.Method {
	case http.MethodGet:
		if id != "" {
			out, err := ee.AccessPolicy(ctx, sc.ID, sc.AccountID, id, lang)
			respond(w, out, err)
			return
		}
		b := httpserver.OpenQuery(r)
		q := roleQuery(r, b)
		if !b.ValidFields(w) {
			return
		}
		out, err := ee.AccessPolicies(ctx, sc.ID, sc.AccountID, r.URL.Query().Get("resource_type"), q)
		respond(w, out, err)
	case http.MethodDelete:
		err := ee.DeletePolicy(ctx, sc.ID, sc.AccountID, id, lang)
		respond(w, map[string]string{"result": "success"}, err)
	default:
		var out commercial.AccessPolicy
		var err error
		if r.Method == http.MethodPost && id != "" {
			out, err = ee.CopyPolicy(ctx, sc.ID, sc.AccountID, id, lang)
		} else {
			request, ok := policyMutation(w, r, id == "")
			if !ok {
				return
			}
			out, err = ee.SavePolicy(ctx, sc.ID, sc.AccountID, id, lang, request)
		}
		if err != nil {
			WriteError(w, err)
			return
		}
		status := http.StatusOK
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		httpserver.WriteJSON(w, status, out)
	}
}

func policyMutation(w http.ResponseWriter, r *http.Request, create bool) (commercial.PolicyMutation, bool) {
	model := "_AccessPolicyUpdateRequest"
	if create {
		model = "_AccessPolicyCreateRequest"
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, bodyLimit)
	var v commercial.PolicyMutation
	if !ok {
		return v, false
	}
	name := b.String("name", true, 0)
	if create {
		if kind := b.String("resource_type", true, 0); kind != nil {
			switch *kind {
			case "app", "dataset", "agent":
				v.Kind = *kind
			default:
				b.Reject("resource_type", "enum", "Input should be 'app', 'dataset' or 'agent'")
			}
		}
	}
	v.Description = b.StringDefault("description", "", 0)
	v.Permissions = roleStrings(b, "permission_keys", false)
	if !b.ValidFields(w) {
		return v, false
	}
	v.Name = *name
	return v, true
}
