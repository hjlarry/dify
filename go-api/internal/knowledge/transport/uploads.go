package transport

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) files(mux *http.ServeMux) {
	const base = "/console/api/files/"
	remote := AppFiles{Files: a.Service.Files, Remote: a.Remote}
	a.handle(mux, "GET", "/console/api/remote-files/{uri...}", "", false, remote.consoleRemote)
	a.handle(mux, "POST", "/console/api/remote-files/upload", "", false, remote.consoleRemote)
	mux.HandleFunc("GET /files/workspaces/{tenant}/webapp-logo", a.logo)
	mux.HandleFunc("GET /console/api/accounts/{owner}/avatars/{file}", a.avatar)
	a.handle(mux, "POST", "/console/api/workspaces/custom-config/webapp-logo/upload", "", false, a.uploadLogo)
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
			writeError(w, err)
			return
		}
		download, _ := strconv.ParseBool(values.Get("as_attachment"))
		serveUpload(w, r, u, b, download)
	})
}

func serveUpload(w http.ResponseWriter, r *http.Request, file domain.Upload, data []byte, download bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	fileHeaders(w.Header(), file, download)
	http.ServeContent(w, r, file.Name, file.Created, bytes.NewReader(data))
}

// Missing or active content is only served as a download, except for SVG
// previews with a script-free, sandboxed origin. Inspect both stored and
// filename extensions because imported metadata need not agree.
func fileHeaders(h http.Header, file domain.Upload, download bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	media, _, err := mime.ParseMediaType(file.Media)
	active := err != nil || strings.HasSuffix(media, "+xml") || media == "text/html" || media == "text/xml" || media == "application/xml" || media == "text/xsl"
	svg, zipped := media == "image/svg+xml", false
	for _, ext := range []string{file.Extension, path.Ext(file.Name)} {
		switch strings.TrimLeft(strings.ToLower(ext), ".") {
		case "htm", "html", "xhtml", "xht", "xml", "xsl", "xslt":
			active = true
		case "svg":
			svg, active = true, true
		case "svgz":
			zipped, active = true, true
		}
	}
	if active && svg && !zipped && !download {
		h.Set("Content-Disposition", "inline")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
		media = "image/svg+xml"
	} else if download || active {
		media = "application/octet-stream"
		disposition := "attachment"
		if file.Name != "" {
			disposition += "; filename*=UTF-8''" + strings.ReplaceAll(url.QueryEscape(file.Name), "+", "%20")
		}
		h.Set("Content-Disposition", disposition)
		if active {
			h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		}
	}
	h.Set("Content-Type", media)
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
	return readMultipart(w, r, limit, false)
}

func readMultipart(w http.ResponseWriter, r *http.Request, limit int64, requireMedia bool) (*domain.FileInput, map[string]string, error) {
	return readLimitedMultipart(w, r, limit, requireMedia, nil)
}

// Use the file's own limit as soon as the part headers are available.
func readLimitedMultipart(w http.ResponseWriter, r *http.Request, limit int64, requireMedia bool, partLimit func(name, media string) int64) (*domain.FileInput, map[string]string, error) {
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
		media, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		size := limit
		if partLimit != nil {
			size = min(size, partLimit(filename, media))
		}
		data, err := io.ReadAll(io.LimitReader(part, size+1))
		if err != nil || int64(len(data)) > size {
			return nil, nil, domain.ErrTooLarge
		}
		if requireMedia && media == "" {
			return nil, nil, domain.ErrType
		}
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
	if dataset {
		if scope.Role == "normal" {
			return domain.ErrForbidden
		}
		if err := a.Service.CheckDocumentUpload(r.Context(), scope.Tenant); err != nil {
			return err
		}
	}
	u, err := files.Save(r.Context(), scope, *input, dataset)
	if errors.Is(err, domain.ErrBlocked) {
		// Only Console uploads include the rejected extension in the response.
		blocked := *domain.ErrBlocked
		blocked.Message = "File extension '" + strings.ToLower(path.Ext(input.Name)) + "' is not allowed for security reasons"
		return &blocked
	}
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

func (a API) logo(w http.ResponseWriter, r *http.Request) {
	f := a.Service.Files
	u, err := f.Store.WorkspaceLogo(r.Context(), r.PathValue("tenant"))
	if err != nil {
		writeError(w, err)
		return
	}
	if domain.FileKind(u.Extension) != "image" {
		writeError(w, domain.ErrType)
		return
	}
	data, err := f.Bytes(r.Context(), u)
	if err != nil {
		writeError(w, err)
		return
	}
	fileHeaders(w.Header(), u, false)
	_, _ = w.Write(data)
}

func (a API) uploadLogo(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if err := a.Service.Auth.RequireWorkspaceCustom(r.Context(), scope.Tenant); err != nil {
		return err
	}
	files := a.Service.Files
	input, _, err := multipartInput(w, r, int64(files.Limits.Image)<<20)
	if err != nil {
		return err
	}
	if input == nil {
		return domain.ErrNoFile
	}
	switch strings.ToLower(path.Ext(input.Name)) {
	case ".svg", ".png":
	default:
		return domain.ErrType
	}
	u, err := files.Save(r.Context(), scope, *input, false)
	return respond(w, http.StatusCreated, object{"id": u.ID}, err)
}
