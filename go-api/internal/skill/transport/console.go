package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	"github.com/langgenius/dify/go-api/internal/skill/repo"
	"github.com/langgenius/dify/go-api/internal/skill/usecase"
)

type API struct {
	Models    usecase.Resolver
	Client    usecase.Client
	Transfers *datasets.Transfers
	Uploads   knowledge.UploadLimits
	Store     *repo.Store
	Auth      *accounts.Console
	Required  func(http.HandlerFunc) http.HandlerFunc
}

const root = "/console/api/workspaces/current/skills"

func (a API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+root+"/{skill_id}/assist/messages", a.console("", a.assist))
	mux.HandleFunc("GET "+root+"/{skill_id}/references", a.console("", a.references))
	mux.HandleFunc("GET /console/api/workspaces/current/agents/{agent_id}/skills", a.console("", a.agentSkills))
	mux.HandleFunc("PUT /console/api/workspaces/current/agents/{agent_id}/skills", a.editor(a.agentSkills))
	mux.HandleFunc("POST "+root+"/{skill_id}/duplicate", a.console("skill_edit", a.duplicate))
	mux.HandleFunc("DELETE "+root+"/{skill_id}", a.console("skill_delete", a.remove))
	mux.HandleFunc("POST "+root+"/{skill_id}/publish", a.console("skill_publish", a.publish))
	mux.HandleFunc("POST "+root+"/{skill_id}/restore", a.console("skill_publish", a.restore))
	mux.HandleFunc("GET "+root+"/{skill_id}/versions", a.console("", a.versions))
	mux.HandleFunc("GET "+root+"/{skill_id}/versions/{version_id}", a.console("", a.version))
	mux.HandleFunc("PATCH "+root+"/{skill_id}/versions/{version_id}", a.editor(a.version))
	mux.HandleFunc("DELETE "+root+"/{skill_id}/versions/{version_id}", a.editor(a.version))
	mux.HandleFunc("GET "+root+"/{skill_id}/files/preview", a.console("", a.content))
	mux.HandleFunc("GET "+root+"/{skill_id}/files/content", a.console("", a.content))
	mux.HandleFunc("POST "+root+"/import", a.console("skill_edit", a.importPackage))
	mux.HandleFunc("GET "+root+"/{skill_id}/export", a.console("skill_view", a.exportDraft))
	mux.HandleFunc("POST "+root+"/files/upload", a.editor(a.upload))
	mux.HandleFunc("POST "+root+"/{skill_id}/files/check", a.editor(a.check))
	mux.HandleFunc("PUT "+root+"/{skill_id}/files", a.editor(a.files))
	mux.HandleFunc("PATCH "+root+"/{skill_id}/files", a.editor(a.files))
	mux.HandleFunc("GET "+root, a.console("skill_view", a.list))
	mux.HandleFunc("GET "+root+"/tags", a.console("", a.tags))
	mux.HandleFunc("GET "+root+"/{skill_id}", a.console("skill_view", a.detail))
	mux.HandleFunc("POST "+root, a.console("skill_edit", a.create))
	mux.HandleFunc("PATCH "+root+"/{skill_id}", a.console("skill_edit", a.edit))
}

type handler func(http.ResponseWriter, *http.Request, domain.Scope) error

func (a API) allowed(ctx context.Context, s identity.ConsoleSubject, scene string) (bool, error) {
	if scene == "" {
		return true, nil
	}
	if a.Auth.Config.RBACEnabled {
		return a.Auth.Enterprise.CheckAccess(ctx, s.ID, s.AccountID, scene, "", "")
	}
	return scene == "skill_view" || s.Role == "owner" || s.Role == "admin" || s.Role == "editor", nil
}

func (a API) console(scene string, h handler) http.HandlerFunc {
	return a.Required(func(w http.ResponseWriter, r *http.Request) {
		sub, _ := identity.Console(r.Context())
		allowed, err := a.allowed(r.Context(), sub, scene)
		if err == nil && !allowed {
			err = identity.ErrMemberDenied
		}
		if err == nil {
			err = h(w, r, domain.Scope{Tenant: sub.ID, Account: sub.AccountID})
		}
		if err != nil {
			writeError(w, err)
		}
	})
}

func writeError(w http.ResponseWriter, err error) {
	var failure *domain.Failure
	var rejection *identity.Rejection
	switch {
	case errors.As(err, &failure):
		httpserver.WriteJSON(w, failure.Status, httpserver.ErrorResponse{Status: failure.Status, Code: failure.Code, Message: failure.Message, Details: failure.Details})
	case errors.As(err, &rejection):
		httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
	default:
		httpserver.WriteError(w, 503, "service_unavailable", "Service temporarily unavailable.")
	}
}

func send(w http.ResponseWriter, status int, v any, err error) error {
	if err == nil {
		httpserver.WriteJSON(w, status, v)
	}
	return err
}

func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return domain.Fail("invalid_request", "Invalid skill request.")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(v); err != nil || dec.Decode(new(any)) != io.EOF {
		return domain.Fail("invalid_request", "Invalid skill request.")
	}
	return nil
}

func (a API) list(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	b := httpserver.OpenQuery(r)
	q := domain.Query{Page: b.QueryInt("page", 1, 1, 99999), Limit: b.QueryInt("limit", 20, 1, 100), Keyword: r.URL.Query().Get("keyword"), Tags: r.URL.Query()["tag"]}
	if !b.ValidFields(w) {
		return nil
	}
	out, err := a.Store.List(r.Context(), sc, q)
	return send(w, 200, out, err)
}

func (a API) tags(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	tags, err := a.Store.Tags(r.Context(), sc)
	return send(w, 200, map[string]any{"data": tags}, err)
}
func (a API) detail(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	out, err := a.Store.Draft(r.Context(), sc, r.PathValue("skill_id"))
	return send(w, 200, out, err)
}

func (a API) create(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	in := domain.Create{Tags: []string{}, Icon: "📄"}
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	if in.Tags == nil {
		return domain.Fail("invalid_request", "Invalid skill request.")
	}
	if in.Name != nil {
		if _, err := domain.Name(*in.Name); err != nil {
			return domain.Fail("invalid_request", err.Error())
		}
	}
	out, err := a.Store.Create(r.Context(), sc, in)
	return send(w, 201, out, err)
}

func (a API) edit(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in domain.Metadata
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	out, err := a.Store.Edit(r.Context(), sc, r.PathValue("skill_id"), in)
	return send(w, 200, out, err)
}

func (a API) duplicate(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	out, err := a.Store.Duplicate(r.Context(), sc, r.PathValue("skill_id"))
	return send(w, 201, out, err)
}

func (a API) remove(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in struct {
		Confirmation *string `json:"confirmation_name"`
	}
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	id := r.PathValue("skill_id")
	err := a.Store.Delete(r.Context(), sc, id, in.Confirmation)
	return send(w, 200, map[string]any{"id": id, "deleted": true}, err)
}

func (a API) agentSkills(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	agent := r.PathValue("agent_id")
	if r.Method == http.MethodPut {
		var in struct {
			IDs []string `json:"skill_ids"`
		}
		if err := decode(w, r, &in, 1<<20); err != nil {
			return err
		}
		out, err := a.Store.ReplaceBindings(r.Context(), sc, agent, in.IDs)
		return send(w, 200, out, err)
	}
	out, err := a.Store.Bindings(r.Context(), sc, agent)
	return send(w, 200, out, err)
}

func (a API) references(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	out, err := a.Store.References(r.Context(), sc, r.PathValue("skill_id"))
	return send(w, 200, map[string]any{"data": out}, err)
}

func (a API) assist(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in domain.Assist
	if err := decode(w, r, &in, 2<<20); err != nil {
		return err
	}
	if err := in.Validate(); err != nil {
		return err
	}
	stream, err := sse.NewWriter(w)
	if err != nil {
		return err
	}
	author := usecase.Author{Store: a.Store, Models: a.Models, Client: a.Client}
	// Further errors are either SSE error events or a closed response stream.
	_ = author.Stream(r.Context(), sc, r.PathValue("skill_id"), in, stream.WriteData)
	return nil
}
