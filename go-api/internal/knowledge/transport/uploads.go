package transport

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	auth "github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) files(mux *http.ServeMux) {
	const base = "/console/api/files/"
	for _, method := range []string{"GET", "POST"} {
		a.handle(mux, method, base+"upload", "", false, a.upload)
	}
	a.handle(mux, "GET", base+"support-type", "", false, a.extensions)
	a.handle(mux, "GET", base+"{file}/preview", "", false, a.preview)
	mux.HandleFunc("GET /files/{file}/{action}", func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		id, action := r.PathValue("file"), r.PathValue("action")
		stamp, nonce, signature := values.Get("timestamp"), values.Get("nonce"), values.Get("sign")
		var u domain.Upload
		var b []byte
		var err error
		switch {
		case id == "tools":
			u, b, err = a.Service.Files.SignedTool(r.Context(), action, stamp, nonce, signature)
		case action == "image-preview" || action == "file-preview":
			u, b, err = a.Service.Files.Signed(r.Context(), id, strings.TrimSuffix(action, "-preview"), stamp, nonce, signature)
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			auth.WriteError(w, err)
			return
		}
		download, _ := strconv.ParseBool(values.Get("as_attachment"))
		serveUpload(w, r, u, b, download)
	})
}

func serveUpload(w http.ResponseWriter, r *http.Request, file domain.Upload, data []byte, download bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	media, _, err := mime.ParseMediaType(file.Media)
	if err != nil {
		media = "application/octet-stream"
	}
	switch strings.ToLower(file.Extension) {
	case "htm", "html", "xhtml", "xml":
		download = true
	}
	switch media {
	case "text/html", "application/xhtml+xml", "text/xml", "application/xml":
		download = true
	}
	if download {
		media = "application/octet-stream"
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(file.Name))
	}
	w.Header().Set("Content-Type", media)
	http.ServeContent(w, r, file.Name, file.Created, bytes.NewReader(data))
}

func (a API) extensions(w http.ResponseWriter, _ *http.Request, _ domain.Scope) error {
	exts := []string{}
	for _, s := range a.Service.Files.Limits.Documents {
		exts = append(exts, s, strings.ToUpper(s))
	}
	slices.Sort(exts)
	return respond(w, 200, object{"allowed_extensions": exts}, nil)
}

// Stream the multipart body once. Read the original Content-Disposition
// filename so a client-supplied path isn't silently converted to a base name.
func multipartInput(w http.ResponseWriter, r *http.Request, limit int64) (*domain.FileInput, map[string]string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit+maxBody+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, nil, domain.ErrNoFile
	}
	fields := make(map[string]string)
	var input *domain.FileInput
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return nil, nil, domain.ErrTooLarge
			}
			return nil, nil, domain.Invalid("Invalid multipart upload.")
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			return nil, nil, domain.Invalid("Invalid multipart upload.")
		}
		name := params["name"]
		filename, isFile := params["filename"]
		if !isFile {
			if len(fields) >= 32 {
				return nil, nil, domain.Invalid("Too many form fields.")
			}
			b, err := io.ReadAll(io.LimitReader(part, maxBody+1))
			if err != nil || len(b) > maxBody {
				return nil, nil, domain.ErrTooLarge
			}
			fields[name] = string(b)
			continue
		}
		if input != nil {
			return nil, nil, domain.ErrTooMany
		}
		if name != "file" {
			return nil, nil, domain.ErrNoFile
		}
		if filename == "" {
			return nil, nil, domain.ErrFileName
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil || int64(len(data)) > limit {
			return nil, nil, domain.ErrTooLarge
		}
		media, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		input = &domain.FileInput{Name: filename, Media: cmp.Or(media, "application/octet-stream"), Data: data}
	}
	return input, fields, nil
}

func (a API) upload(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	files := a.Service.Files
	l := files.Limits
	if r.Method != "POST" {
		return respond(w, 200, l, nil)
	}
	input, fields, err := multipartInput(w, r, int64(max(l.File, l.Knowledge, l.Image, l.Audio, l.Video))<<20)
	if err != nil {
		return err
	}
	if input == nil {
		return domain.ErrNoFile
	}
	dataset := cmp.Or(r.URL.Query().Get("source"), fields["source"]) == "datasets"
	if dataset && scope.Role == "normal" {
		return domain.ErrForbidden
	}
	u, err := files.Save(r.Context(), scope, *input, dataset)
	return respond(w, 201, u.Response(), err)
}

func (a API) preview(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	files := a.Service.Files
	u, err := files.Store.Upload(r.Context(), scope.Tenant, r.PathValue("file"))
	if err != nil {
		return err
	}
	text, err := files.Extract(r.Context(), u)
	if err != nil {
		return err
	}
	runes := []rune(text)
	return respond(w, 200, object{"content": string(runes[:min(3000, len(runes))])}, nil)
}
