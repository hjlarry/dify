package transport

import (
	"net/http"
	"net/url"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a AppFiles) WebRemote(w http.ResponseWriter, r *http.Request) {
	user, _ := identity.Web(r.Context())
	if err := a.remote(w, r, domain.Scope{Tenant: user.Tenant}, user.App, user.User); err != nil {
		writeError(w, err)
	}
}
func (a AppFiles) consoleRemote(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	return a.remote(w, r, scope, "", "")
}

// The original clients send both encoded path URLs and unescaped query
// components. Preserve the original parameter order, repeats and escapes.
func remoteURI(r *http.Request) string {
	uri := r.PathValue("uri")
	if decoded, err := url.PathUnescape(uri); err == nil {
		uri = decoded
	}
	if q := r.URL.RawQuery; q != "" {
		switch {
		case strings.HasSuffix(uri, "&"), strings.HasSuffix(uri, "?"):
		case strings.Contains(uri, "?"):
			uri += "&"
		default:
			uri += "?"
		}
		uri += q
	}
	return uri
}

func (a AppFiles) remote(w http.ResponseWriter, r *http.Request, scope domain.Scope, app, user string) error {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		info, err := a.Remote.Info(ctx, remoteURI(r))
		return respond(w, 200, info, err)
	}
	var body struct {
		URL *string `json:"url"`
	}
	if !httpserver.DecodeJSON(w, r, &body, maxBody) {
		return nil
	}
	if body.URL == nil {
		httpserver.MissingFields(w, "url")
		return nil
	}
	in, err := a.Remote.Fetch(ctx, *body.URL, a.Files.Limits)
	if err != nil {
		return err
	}
	var u domain.Upload
	if scope.Account != "" {
		u, err = a.Files.Save(ctx, scope, in, false)
	} else {
		u, err = a.Files.SaveVisitor(ctx, scope.Tenant, app, user, in, false)
	}
	if err != nil {
		return err
	}
	return a.signedUpload(w, u)
}

func (a AppFiles) signedUpload(w http.ResponseWriter, u domain.Upload) error {
	uri, err := a.Files.URL(u.ID, "file", false)
	if err != nil {
		return err
	}
	return respond(w, 201, object{"id": u.ID, "name": u.Name, "size": u.Size, "extension": u.Extension, "url": uri,
		"mime_type": u.Media, "created_by": u.Actor, "created_at": u.Created.Unix()}, nil)
}
