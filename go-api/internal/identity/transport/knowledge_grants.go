package transport

import (
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const agentAccess = prefix + "knowledge-fs/agent-access"

func (c Console) registerKnowledgeConnections(mux *http.ServeMux) {
	mux.HandleFunc("POST "+agentAccess+"/tokens", c.browserApproval(c.knowledgeConnections))
	for _, route := range []string{
		"GET " + agentAccess,
		"PATCH " + agentAccess + "/grants/{grant_id}", "DELETE " + agentAccess + "/grants/{grant_id}",
		"GET " + agentAccess + "/workspace", "PATCH " + agentAccess + "/workspace",
	} {
		mux.HandleFunc(route, c.Required(c.knowledgeConnections))
	}
}

func grantDocument(g domain.KnowledgeGrant, admin bool) map[string]any {
	var owner, hint, client any
	if admin {
		owner = map[string]any{"id": g.Account, "name": g.AccountName, "email": g.Email}
	}
	if g.Hint != "" {
		hint = g.Hint
	}
	if g.Client != "" {
		client = g.Client
	}
	return map[string]any{"id": g.ID, "kind": g.Kind, "name": g.Name, "client_name": client, "scopes": g.Scopes, "knowledge_base_ids": g.Controls,
		"created_at": utcISO(g.CreatedAt), "expires_at": optionalISO(g.ExpiresAt), "last_used_at": optionalISO(g.LastUsedAt), "token_hint": hint, "account": owner}
}

func grantDocuments(grants []domain.KnowledgeGrant, admin bool) []map[string]any {
	items := make([]map[string]any, len(grants))
	for i, g := range grants {
		items[i] = grantDocument(g, admin)
	}
	return items
}

func (c Console) knowledgeConnections(w http.ResponseWriter, r *http.Request) {
	if !c.Auth.Config.KnowledgeFS {
		httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	body := map[string]any{}
	if r.Method == "POST" || r.Method == "PATCH" {
		if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
			return
		}
	}
	switch r.URL.Path {
	case agentAccess:
		settings, err := c.Auth.DescribeMCPKnowledge(ctx, sc.ID, sc.AccountID)
		if err != nil {
			WriteError(w, err)
			return
		}
		grants, err := c.Auth.Accounts.KnowledgeGrants(ctx, sc.ID, sc.AccountID)
		if err != nil {
			WriteError(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, map[string]any{"available": !c.Auth.Config.DisableKnowledgeMCP, "agent_access_enabled": settings.Enabled, "blocked_knowledge_base_ids": settings.Blocked, "mcp_url": c.mcpURLs(r).issuer + domain.KnowledgeResource, "grants": grantDocuments(grants, false)})
	case agentAccess + "/workspace":
		var enabled *bool
		if r.Method == "PATCH" {
			value, valid := httpserver.InputBool(body["enabled"])
			if !valid || len(body) != 1 {
				invalid(w, "Expected the enabled flag.")
				return
			}
			enabled = &value
		}
		grants, status, err := c.Auth.WorkspaceKnowledgeGrants(ctx, sc, enabled)
		if err != nil {
			WriteError(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, map[string]any{"agent_access_enabled": status, "grants": grantDocuments(grants, true)})
	default:
		c.modifyKnowledgeGrant(w, r, sc, body)
	}
}

func (c Console) modifyKnowledgeGrant(w http.ResponseWriter, r *http.Request, sc domain.ConsoleSubject, body map[string]any) {
	var ids []string
	if r.Method != "DELETE" {
		raw, _ := body["knowledge_base_ids"].([]any)
		if len(raw) == 0 || len(raw) > 100 {
			invalid(w, "Choose between 1 and 100 knowledge bases")
			return
		}
		for _, value := range raw {
			id, ok := value.(string)
			if !ok {
				invalid(w, "Knowledge base ids must be strings")
				return
			}
			ids = append(ids, id)
		}
		delete(body, "knowledge_base_ids")
	}
	if r.Method == "POST" {
		name, _ := body["name"].(string)
		delete(body, "name")
		days := new(int)
		*days = 30
		if value, provided := body["expires_in_days"]; provided {
			delete(body, "expires_in_days")
			if value == nil {
				days = nil
			} else {
				n, err := httpserver.OpenInteger(fmt.Sprint(value))
				if err != nil || n < 1 || n > 365 {
					invalid(w, "expires_in_days must be null or between 1 and 365")
					return
				}
				*days = n
			}
		}
		if name == "" || utf8.RuneCountInString(name) > 100 || len(body) != 0 {
			invalid(w, "Invalid personal token request.")
			return
		}
		grant, token, err := c.Auth.IssueKnowledgeToken(r.Context(), sc, name, ids, days)
		if err != nil {
			writeConsentError(w, err)
			return
		}
		httpserver.WriteJSON(w, 201, map[string]any{"grant": grantDocument(grant, false), "token": token})
		return
	}
	if len(body) > 0 {
		invalid(w, "Unexpected connection fields.")
		return
	}
	grant, err := c.Auth.ChangeKnowledgeGrant(r.Context(), sc, r.PathValue("grant_id"), ids, r.Method == "DELETE")
	if err != nil {
		writeConsentError(w, err)
		return
	}
	if r.Method == "DELETE" {
		w.WriteHeader(204)
		return
	}
	httpserver.WriteJSON(w, 200, grantDocument(grant, false))
}
