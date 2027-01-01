package transport

import (
	"cmp"
	"context"
	"crypto/hmac"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) workspaceEngine(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Engine      string `json:"engine"`
		WorkspaceID string `json:"workspace_id"`
	}
	if r.Method == http.MethodPut {
		if !httpserver.DecodeJSON(w, r, &in, 4096) {
			return
		}
		if in.WorkspaceID == "" || in.Engine == "" {
			invalid(w, "Both workspace_id and engine are required.")
			return
		}
	} else {
		in.WorkspaceID = s.ID
	}
	data, err := c.Auth.WorkspaceEngine(r.Context(), s, in.WorkspaceID, in.Engine)
	respond(w, data, err)
}

func (c Console) engineRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Dify-Engine", domain.ClassicEngine)
	key := c.Auth.Config.EngineRouteKey
	if key == "" || !hmac.Equal([]byte(r.Header.Get("X-Dify-Route-Key")), []byte(key)) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Millisecond)
	defer cancel()
	original, err := url.ParseRequestURI(r.Header.Get("X-Original-URI"))
	if err == nil && !original.IsAbs() && original.Host == "" {
		engine := c.Auth.RouteEngine(ctx, c.engineIdentity(r, original))
		w.Header().Set("X-Dify-Engine", engine)
	}
	w.WriteHeader(http.StatusNoContent)
}

// Match the identifying field of each protocol. A caller can have console
// cookies while using another workspace's app, bearer, form or webhook.
func (c Console) engineIdentity(r *http.Request, u *url.URL) domain.EngineIdentity {
	var id domain.EngineIdentity
	path := u.Path
	switch {
	case strings.HasPrefix(path, prefix):
		id.Kind, id.Key = domain.EngineAccount, c.accessToken(r)
	case strings.HasPrefix(path, "/v1/"):
		id.Kind, id.Key = domain.EngineService, domain.Bearer(r.Header.Get("Authorization"))
		id.AppID = r.Header.Get("X-Dify-App-ID")
		if path == "/v1/datasets" || strings.HasPrefix(path, "/v1/datasets/") || strings.HasPrefix(path, "/v1/knowledge-fs/") {
			id.Kind = domain.EngineDataset
			id.AppID = ""
		}
	case strings.HasPrefix(path, "/api/form/human_input/"):
		id.Kind = domain.EngineForm
		id.Key, _, _ = strings.Cut(strings.TrimPrefix(path, "/api/form/human_input/"), "/")
	case strings.HasPrefix(path, "/api/"):
		id.Kind, id.Key = domain.EngineSite, r.Header.Get("X-App-Code")
		q := u.Query()
		switch path {
		case "/api/passport/status":
			id.Key = cmp.Or(q.Get("app_code"), id.Key)
		case "/api/webapp/access-mode":
			id.Key = cmp.Or(q.Get("appCode"), q.Get("app_code"))
			id.AppID = cmp.Or(q.Get("appId"), q.Get("app_id"))
		case "/api/webapp/permission":
			id.AppID = q.Get("appId")
		case "/api/passport":
			// New passports resolve by publication code alone.
		default:
			id.AppID = c.Auth.WebRouteApp(id.Key, c.webPassport(r, id.Key))
		}
	case path == domain.OriginalKnowledgeResource || path == domain.KnowledgeResource:
		id.Kind, id.Key = domain.EngineKnowledge, openToken(r)
	case strings.HasPrefix(path, "/mcp/server/") && strings.HasSuffix(path, "/mcp"):
		id.Kind = domain.EngineMCP
		id.Key = strings.TrimSuffix(strings.TrimPrefix(path, "/mcp/server/"), "/mcp")
	case strings.HasPrefix(path, "/triggers/"):
		kind, code, _ := strings.Cut(strings.TrimPrefix(path, "/triggers/"), "/")
		switch kind {
		case "plugin":
			id.Kind, id.Key = domain.EnginePlugin, code
		case "webhook", "webhook-debug":
			id.Kind, id.Key = domain.EngineWebhook, code
		}
	}
	if strings.ContainsRune(id.Key, 0) || strings.ContainsRune(id.AppID, 0) {
		return domain.EngineIdentity{}
	}
	return id
}
