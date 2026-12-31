package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterGrantMint(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /inner/api/enterprise/file-grants", guard(a.mintDeploymentGrant))
}

func (a API) deploymentFiles(mux *http.ServeMux) {
	mux.HandleFunc("POST /files/appdeploy/remote-upload", a.deploymentHandler("upload", a.deploymentRemote))
	mux.HandleFunc("POST /files/appdeploy/resolve", a.deploymentHandler("resolve", a.resolveDeployment))
	mux.HandleFunc("GET /files/appdeploy/{file}/content", a.deploymentContent)
	mux.HandleFunc("POST /files/appdeploy/upload", a.deploymentHandler("upload", a.deploymentUpload(false)))
	mux.HandleFunc("POST /files/appdeploy/produced", a.deploymentHandler("produce", a.deploymentUpload(true)))
}

type deploymentAction func(http.ResponseWriter, *http.Request, domain.DeploymentUser) error

func (a API) deploymentHandler(scope string, action deploymentAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "bearer") || token == "" {
			writeError(w, domain.ErrInvalidGrant)
			return
		}
		owner, err := a.Service.Files.AuthorizeDeployment(token, scope, time.Now())
		if err == nil {
			err = action(w, r, owner)
		}
		if err != nil {
			writeError(w, err)
		}
	}
}

func fileRefs(data object, key string) ([]domain.GrantFileRef, bool) {
	raw, present := data[key]
	if !present {
		return nil, true
	}
	list, ok := raw.([]any)
	if !ok || len(list) > domain.MaxGrantFiles {
		return nil, false
	}
	refs := make([]domain.GrantFileRef, len(list))
	for i, item := range list {
		m, _ := item.(object)
		id, ok := m["id"].(string)
		kind, _ := m["kind"].(string)
		if !ok || kind != "upload" && kind != "tool" {
			return nil, false
		}
		refs[i] = domain.GrantFileRef{ID: id, Kind: kind}
	}
	return refs, true
}

func grantInteger(raw any) (int64, bool) {
	var value string
	switch n := raw.(type) {
	case json.Number:
		value = n.String()
	case string:
		value = n
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
	v, err := httpserver.OpenInteger(value)
	return int64(v), err == nil
}

func grantRequest(data object) (domain.FileGrantRequest, error) {
	var g domain.FileGrantRequest
	tenant, tenantOK := data["tenant_id"].(string)
	app, appOK := data["app_id"].(string)
	subject, subjectOK := data["subject"].(string)
	scopes, scopesOK := data["scopes"].([]any)
	ttl, ttlOK := grantInteger(data["ttl_seconds"])
	if !tenantOK || !appOK || !subjectOK || !scopesOK || !ttlOK || ttl <= 0 {
		return g, domain.ErrGrantRequest
	}
	g.Tenant, g.App, g.Subject, g.TTL = tenant, app, subject, ttl
	g.Scopes = make([]string, len(scopes))
	for i, raw := range scopes {
		scope, _ := raw.(string)
		if !domain.ValidGrantScope(scope) {
			return g, domain.ErrGrantRequest
		}
		g.Scopes[i] = scope
	}
	if raw, present := data["is_anonymous"]; present {
		anon, ok := httpserver.InputBool(raw)
		if !ok {
			return g, domain.ErrGrantRequest
		}
		g.Anonymous = anon
	}
	if raw := data["run_deadline"]; raw != nil {
		deadline, ok := grantInteger(raw)
		if !ok {
			return g, domain.ErrGrantRequest
		}
		g.Deadline = &deadline
	}
	if raw := data["actor_key_digest"]; raw != nil {
		if _, ok := raw.(string); !ok {
			return g, domain.ErrGrantRequest
		}
	}
	var ok bool
	g.Files, ok = fileRefs(data, "file_ids")
	if !ok {
		return g, domain.ErrGrantRequest
	}
	g.Optional, ok = fileRefs(data, "optional_file_ids")
	if !ok {
		return g, domain.ErrGrantRequest
	}
	return g, nil
}

func (a API) mintDeploymentGrant(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var data object
	if !httpserver.DecodeJSON(w, r, &data, maxBody) {
		return
	}
	request, err := grantRequest(data)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := a.Service.Files.MintDeploymentGrant(r.Context(), request, time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}

func (a API) resolveDeployment(w http.ResponseWriter, r *http.Request, user domain.DeploymentUser) error {
	var data object
	if !httpserver.DecodeJSON(w, r, &data, maxBody) {
		return nil
	}
	refs, ok := fileRefs(data, "files")
	if !ok {
		return domain.ErrFileRequest
	}
	files, err := a.Service.Files.ResolveDeploymentFiles(r.Context(), user, refs, time.Now())
	return respond(w, 200, object{"files": files}, err)
}

func (a API) deploymentContent(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	raw := r.PathValue("file")
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		writeError(w, domain.ErrGrantFile)
		return
	}
	file, reader, err := a.Service.Files.DeploymentContent(r.Context(), id.String(), r.URL.Query().Get("token"), time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	defer func() { _ = reader.Close() }()
	h.Set("X-Content-Type-Options", "nosniff")
	kind, _, _ := strings.Cut(file.Media, ";")
	media := strings.ToLower(strings.TrimSpace(kind))
	switch media {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		h.Set("Content-Type", media)
	default:
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(file.Name), "+", "%20"))
	}
	if file.Size > 0 {
		h.Set("Content-Length", strconv.FormatInt(file.Size, 10))
	}
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = io.CopyN(w, reader, file.Size)
	}
}

func (a API) deploymentUpload(produced bool) deploymentAction {
	return func(w http.ResponseWriter, r *http.Request, user domain.DeploymentUser) error {
		files := a.Service.Files
		l := files.Limits
		input, _, err := readLimitedMultipart(w, r, int64(max(l.File, l.Image, l.Audio, l.Video))<<20, false, func(name, media string) int64 { return files.DeploymentLimit(name, media, produced) })
		if err != nil {
			return err
		}
		if input == nil {
			return domain.ErrNoFile
		}
		var result object
		if produced {
			result, err = files.DeploymentProduct(r.Context(), user, *input)
		} else {
			result, err = files.DeploymentUpload(r.Context(), user, *input)
		}
		return respond(w, 201, result, err)
	}
}

func (a API) deploymentRemote(w http.ResponseWriter, r *http.Request, user domain.DeploymentUser) error {
	var data object
	if !httpserver.DecodeJSON(w, r, &data, maxBody) {
		return nil
	}
	raw, _ := data["url"].(string)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil || len(u.String()) > 2083 {
		return domain.ErrFileRequest
	}
	if u.Path == "" {
		u.Path = "/"
	}
	result, err := a.Service.Files.DeploymentRemote(r.Context(), user, u.String(), a.Remote.FetchDeployment)
	return respond(w, 201, result, err)
}
