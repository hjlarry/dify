package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func agentFileError(w http.ResponseWriter, err error) {
	var rejection *identity.Rejection
	switch {
	case errors.Is(err, domain.ErrFileTenant):
		httpserver.WriteError(w, 404, "tenant_not_found", domain.ErrFileTenant.Error())
	case errors.Is(err, domain.ErrFileUser):
		httpserver.WriteError(w, 404, "user_not_found", domain.ErrFileUser.Error())
	case errors.Is(err, domain.ErrFileAccess):
		httpserver.WriteError(w, 404, "file_not_accessible", domain.ErrFileAccess.Error())
	case errors.Is(err, domain.ErrFileGrant):
		httpserver.WriteError(w, 403, "invalid_plugin_file_upload", domain.ErrFileGrant.Error())
	case errors.As(err, &rejection):
		httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
	default:
		agentError(w, err)
	}
}

func (a API) uploadRequest(w http.ResponseWriter, r *http.Request) {
	var req domain.AgentUpload
	if !agentPayload(w, r, &req) {
		return
	}
	uri, err := a.Service.AgentUploadURI(r.Context(), req)
	if err != nil {
		if req.Authority != nil {
			callFileError(w, err)
		} else {
			agentFileError(w, err)
		}
		return
	}
	httpserver.WriteJSON(w, 200, fields{"upload_uri": uri})
}

func (a API) downloadRequest(w http.ResponseWriter, r *http.Request) {
	req := domain.AgentDownload{Frontend: true}
	if !agentPayload(w, r, &req) {
		return
	}
	data, err := a.Service.AgentDownload(r.Context(), req)
	if err != nil {
		if req.Authority != nil {
			callFileError(w, err)
		} else {
			agentFileError(w, err)
		}
		return
	}
	httpserver.WriteJSON(w, 200, data)
}

func (a API) pluginUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for _, k := range []string{"tenant_id", "user_id", "timestamp", "nonce", "sign"} {
		if len(q[k]) != 1 {
			agentFileError(w, domain.ErrInvalid)
			return
		}
	}
	g := crypto.PluginUpload{Tenant: q.Get("tenant_id"), User: q.Get("user_id"), Role: q.Get("user_from"), Conversation: q.Get("conversation_id")}
	limit := a.Service.PluginUploadLimit()
	if q.Has("max_size") {
		size, err := strconv.ParseInt(q.Get("max_size"), 10, 64)
		if err != nil || size < 0 || len(q["max_size"]) != 1 {
			agentFileError(w, domain.ErrInvalid)
			return
		}
		g.MaxSize = &size
		limit = min(limit, size)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		agentFileError(w, knowledge.ErrNoFile)
		return
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			agentFileError(w, knowledge.ErrNoFile)
			return
		}
		if err != nil {
			agentFileError(w, domain.ErrInvalid)
			return
		}
		if part.FormName() != "file" {
			continue
		}
		g.Filename = part.FileName()
		if g.Filename == "" {
			agentFileError(w, knowledge.ErrFileName)
			return
		}
		g.MIME, _, err = mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil {
			agentFileError(w, knowledge.ErrType)
			return
		}
		data, err := a.Service.PluginUpload(r.Context(), g, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), part)
		if err != nil {
			agentFileError(w, err)
			return
		}
		httpserver.WriteJSON(w, 201, data)
		return
	}
}
