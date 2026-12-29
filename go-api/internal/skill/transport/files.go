package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

// Matches the legacy edit_permission_required decorator on draft-file and
// version operations. Permission scenes are separate admission requirements.
func (a API) editor(h handler) http.HandlerFunc {
	if a.Auth.Config.RBACEnabled {
		return a.console("", h)
	}
	return a.console("skill_edit", h)
}

func uploadPart(w http.ResponseWriter, r *http.Request, limit int64) (string, string, []byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	reader, err := r.MultipartReader()
	missing := domain.Fail("no_file_uploaded", "no file uploaded")
	if err != nil {
		return "", "", nil, missing
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return "", "", nil, missing
		}
		if err != nil {
			return "", "", nil, domain.Fail("invalid_request", "Invalid multipart payload.")
		}
		if part.FormName() != "file" {
			continue
		}
		name := part.FileName()
		if name == "" {
			_, params, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if _, file := params["filename"]; !file {
				continue
			}
		}
		typ, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return "", "", nil, domain.Fail("invalid_request", "Invalid file data.")
		}
		return name, typ, data, nil
	}
}

func (a API) upload(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	l := a.Uploads
	name, typ, data, err := uploadPart(w, r, int64(max(l.Image, l.Video, l.Audio, l.File))<<20)
	if err != nil {
		return err
	}
	if name == "" {
		return domain.Fail("filename_missing", "filename is required")
	}
	kind := knowledge.FileKind(strings.TrimPrefix(path.Ext(name), "."))
	if int64(len(data)) > int64(l.SizeLimit(kind))<<20 {
		return &domain.Failure{Status: 413, Code: "skill_assistant_attachment_too_large", Message: "Skill Builder attachment exceeds the configured file size limit"}
	}
	out, err := a.Store.Upload(r.Context(), sc, name, typ, data)
	return send(w, 201, out, err)
}

func (a API) check(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in struct {
		Files []domain.Candidate `json:"files"`
	}
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	d, err := a.Store.Draft(r.Context(), sc, r.PathValue("skill_id"))
	if err != nil {
		return err
	}
	results, err := d.CheckFiles(in.Files)
	return send(w, 200, map[string]any{"data": results}, err)
}

func (a API) files(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var tree domain.Tree
	var op *domain.Operation
	var payload any = &tree
	if r.Method == http.MethodPatch {
		op = &domain.Operation{}
		payload = op
	}
	if err := decode(w, r, payload, a.Store.Limits.Bytes*2+(1<<20)); err != nil {
		return err
	}
	out, err := a.Store.SaveTree(r.Context(), sc, r.PathValue("skill_id"), tree, op)
	return send(w, 200, out, err)
}
