package transport

import (
	"net/http"
	"path"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

var iconTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
	".svg": "image/svg+xml", ".webp": "image/webp", ".ico": "image/vnd.microsoft.icon",
	".tiff": "image/tiff", ".tif": "image/tiff", ".bmp": "image/bmp", ".heif": "image/heif", ".heic": "image/heic",
}

func (a API) asset(w http.ResponseWriter, r *http.Request, tenant, identifier, name string) error {
	mime := "application/octet-stream"
	if identifier == "" {
		mime = iconTypes[strings.ToLower(path.Ext(name))]
		if mime == "" {
			return domain.ErrInvalid
		}
	}
	body, err := a.Service.Daemon.Asset(r.Context(), tenant, identifier, name)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	if identifier == "" {
		h.Set("Cache-Control", "public, max-age=3600")
	} else {
		h.Set("Content-Disposition", "attachment")
		h.Set("Cache-Control", "private, no-store")
	}
	_, err = w.Write(body)
	return err
}

func (a API) pluginAsset(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	id := q.Get("plugin_unique_identifier")
	if !domain.ValidIdentifier(id) {
		return domain.ErrInvalid
	}
	return a.asset(w, r, sc.Tenant, id, q.Get("file_name"))
}

func (a API) pluginIcon(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tenant, err := uuid.Parse(q.Get("tenant_id"))
	if err != nil {
		failure(w, domain.ErrInvalid)
		return
	}
	installed, err := a.Service.Auth.Installed(r.Context())
	if err != nil {
		failure(w, err)
		return
	}
	if !installed {
		failure(w, identity.ErrNotSetup)
		return
	}
	if err := a.asset(w, r, tenant.String(), "", q.Get("filename")); err != nil {
		failure(w, err)
	}
}

// The Web client embeds model icons as images outside authenticated fetches.
// Resolve the filename from the tenant's provider declaration only.
func (a API) modelIcon(w http.ResponseWriter, r *http.Request) {
	tenant, err := uuid.Parse(r.PathValue("tenant"))
	parts := strings.Split(r.PathValue("iconPath"), "/")
	if err != nil || len(parts) < 3 {
		failure(w, domain.ErrInvalid)
		return
	}
	kind, locale := strings.ToLower(parts[len(parts)-2]), parts[len(parts)-1]
	id, err := domain.ParseID(strings.Join(parts[:len(parts)-2], "/"))
	if err != nil || kind != "icon_small" && kind != "icon_small_dark" || locale == "" {
		failure(w, domain.ErrInvalid)
		return
	}
	providers, err := a.Service.Daemon.Providers(r.Context(), tenant.String())
	if err != nil {
		failure(w, err)
		return
	}
	p, err := domain.Find(providers, id)
	if err != nil {
		failure(w, err)
		return
	}
	icons, _ := p.Declaration[kind].(object)
	file, _ := icons["en_US"].(string)
	if strings.EqualFold(locale, "zh_Hans") {
		if zh, _ := icons["zh_Hans"].(string); zh != "" {
			file = zh
		}
	}
	if err := a.asset(w, r, tenant.String(), "", file); err != nil {
		failure(w, err)
	}
}
