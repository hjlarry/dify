package transport

import (
	"net/http"
	"strconv"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type AppAuth interface {
	Handler(bool, func(*http.Request) (string, error), http.HandlerFunc) http.HandlerFunc
}

type AppFiles struct {
	Remote RemoteFiles
	Files  usecase.Files
	Tokens AppAuth
}

func (a AppFiles) read(w http.ResponseWriter, r *http.Request, service bool) (domain.FileInput, map[string]string, error) {
	l := a.Files.Limits
	input, fields, err := readMultipart(w, r, int64(max(l.File, l.Image, l.Audio, l.Video))<<20, service)
	if err != nil {
		return domain.FileInput{}, nil, err
	}
	if input == nil {
		return domain.FileInput{}, nil, domain.ErrNoFile
	}
	return *input, fields, nil
}

func (a AppFiles) save(w http.ResponseWriter, r *http.Request, tenant, app, user string, in domain.FileInput, docs bool) {
	u, err := a.Files.SaveVisitor(r.Context(), tenant, app, user, in, docs)
	if err != nil {
		writeError(w, err)
		return
	}
	httpserver.WriteJSON(w, 201, u.Response())
}

func (a AppFiles) WebUpload(w http.ResponseWriter, r *http.Request) {
	s, _ := identity.Web(r.Context())
	in, fields, err := a.read(w, r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	a.save(w, r, s.Tenant, s.App, s.User, in, fields["source"] == "datasets")
}

func (a AppFiles) ServiceUpload(w http.ResponseWriter, r *http.Request) {
	var file domain.FileInput
	read := func(r *http.Request) (string, error) {
		input, fields, err := a.read(w, r, true)
		file = input
		return fields["user"], err
	}
	a.Tokens.Handler(false, read, func(w http.ResponseWriter, r *http.Request) {
		s, _ := identity.Service(r.Context())
		a.save(w, r, s.TenantID, s.AppID, s.EndUserID, file, false)
	})(w, r)
}

func (a AppFiles) MessagePreview(w http.ResponseWriter, r *http.Request) {
	s, _ := identity.Service(r.Context())
	var download bool
	if q := r.URL.Query(); q.Has("as_attachment") {
		switch strings.ToLower(q.Get("as_attachment")) {
		case "true", "yes", "on", "t", "y", "1":
			download = true
		case "false", "no", "off", "f", "n", "0":
		default:
			httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid as_attachment.")
			return
		}
	}
	u, err := a.Files.Store.MessageUpload(r.Context(), s.TenantID, s.AppID, r.PathValue("file"))
	if err != nil {
		writeError(w, err)
		return
	}
	data, err := a.Files.Bytes(r.Context(), u)
	if err != nil {
		writeError(w, domain.ErrMessageFile)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "public, max-age=3600")
	h.Add("Vary", "Authorization, X-Dify-App-ID")
	if u.Size > 0 {
		h.Set("Content-Length", strconv.FormatInt(u.Size, 10))
	}
	switch u.Media {
	case "audio/aac", "audio/flac", "audio/mp4", "audio/mpeg", "audio/ogg", "audio/wav", "audio/x-m4a", "video/mp4", "video/quicktime", "video/webm":
		h.Set("Accept-Ranges", "bytes")
	}
	fileHeaders(h, u, download)
	_, _ = w.Write(data)
}
