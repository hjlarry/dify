package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) pluginUploadRequest(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	name, _ := b["filename"].(string)
	media, _ := b["mimetype"].(string)
	conv, ok := b["conversation_id"].(string)
	if name == "" || media == "" || !ok && b["conversation_id"] != nil {
		agentFileError(w, domain.ErrInvalid)
		return
	}
	actor.Conversation = conv
	uri, err := a.Service.PluginUploadURL(r.Context(), actor, name, media)
	if err != nil {
		agentFileError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"data": fields{"url": uri}, "error": ""})
}

// Unlike upload requests, download requests name an existing account or
// end-user. Never provision a session here or accept agent-call authority.
func (a API) pluginDownloadRequest(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Tenant string `json:"tenant_id"`
		User   string `json:"user_id"`
		Role   string `json:"user_from"`
		Origin string `json:"invoke_from"`
		File   struct {
			Method    string  `json:"transfer_method"`
			Reference *string `json:"reference"`
			URL       *string `json:"url"`
		} `json:"file"`
		External any `json:"for_external"`
	}
	b.External = true
	if !agentPayload(w, r, &b) {
		return
	}
	external, ok := httpserver.InputBool(b.External)
	f := b.File
	if !ok || f.Method == "remote_url" && f.Reference != nil || f.Method != "remote_url" && f.URL != nil {
		agentFileError(w, domain.ErrInvalid)
		return
	}
	req := domain.AgentDownload{Tenant: b.Tenant, User: b.User, Role: b.Role, Origin: b.Origin, File: domain.FileMapping{Method: f.Method}}
	if f.Reference != nil {
		req.File.Reference = *f.Reference
	}
	if f.URL != nil {
		req.File.URL = *f.URL
	}
	data, err := a.Service.PluginDownload(r.Context(), req, external)
	if err != nil {
		agentFileError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"data": data, "error": ""})
}
