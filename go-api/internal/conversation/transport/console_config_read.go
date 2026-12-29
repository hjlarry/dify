package transport

import (
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) configReads(mux *http.ServeMux, base string) {
	for _, part := range []string{
		"/files/{name}/preview", "/files/{name}/download",
		"/skills/{name}/inspect", "/skills/{name}/download",
		"/skills/{name}/files/preview", "/skills/{name}/files/download", "/skills/{name}/files/content",
	} {
		mux.HandleFunc("GET "+base+part, a.Required(func(w http.ResponseWriter, r *http.Request) {
			c, err := a.consoleConfig(r)
			if err != nil {
				reject(w, err)
				return
			}
			a.readAsset(w, r, c, part)
		}))
	}
}

func (a API) readAsset(w http.ResponseWriter, r *http.Request, c domain.AgentConfig, part string) {
	ctx, name := r.Context(), r.PathValue("name")
	var out fields
	var err error
	switch part {
	case "/files/{name}/preview":
		out, err = a.Service.PreviewConfigFile(ctx, c, name)
	case "/skills/{name}/inspect":
		out, err = a.Service.InspectSkill(ctx, c, name)
	case "/files/{name}/download", "/skills/{name}/download":
		kind := "file"
		if strings.HasPrefix(part, "/skills/") {
			kind = "skill"
		}
		out, err = a.Service.ConfigDownload(ctx, c, kind, name)
		if err == nil {
			uri := out["download_uri"].(string)
			out = fields{"url": strings.TrimRight(a.Service.Workflows.Knowledge.Files.BaseURL, "/") + uri}
		}
	default:
		query := r.URL.Query()
		if !query.Has("path") {
			reject(w, domain.ErrInvalid)
			return
		}
		member, data, err := a.Service.SkillMember(ctx, c, name, query.Get("path"))
		if err != nil {
			reject(w, err)
			return
		}
		switch part {
		case "/skills/{name}/files/content":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(member)}))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(data)
			return
		case "/skills/{name}/files/download":
			args := url.Values{"path": {member}}
			if r.PathValue("app") != "" && query.Get("node_id") != "" {
				args.Set("node_id", query.Get("node_id"))
			}
			if c.Kind == "snapshot" {
				args.Set("version_id", c.Version)
			}
			if c.Kind == "build_draft" {
				args.Set("draft_type", "debug_build")
			}
			out = fields{"url": path.Dir(r.URL.EscapedPath()) + "/content?" + args.Encode()}
		default:
			out = conversation.AssetPreview("path", member, len(data), data)
		}
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, out)
}
