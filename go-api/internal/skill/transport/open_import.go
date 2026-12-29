package transport

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func transferFailure(w http.ResponseWriter, err error) error {
	var p *identity.Rejection
	if !errors.As(err, &p) {
		return err
	}
	switch p.Code {
	case "file_transfers_disabled":
		httpserver.WriteJSON(w, 503, map[string]any{"code": p.Code, "status": 503, "message": p.Message, "hint": "Ask an admin to turn on OPENAPI_MCP_ENABLED."})
	case "transfers_busy":
		w.Header().Set("Retry-After", "5")
		return err
	default:
		status := p.Status
		if p.Code == "upload_not_found" {
			status = 400
		}
		httpserver.WriteError(w, status, p.Code, "files: "+p.Message)
	}
	return nil
}

func openFolder(w http.ResponseWriter, value any, l domain.Limits) ([]byte, error) {
	folder, ok := value.(map[string]any)
	if !ok {
		httpserver.ValidationFailed(w, httpserver.InvalidInput{Type: "dict_type", Loc: []any{"files"}, Message: "Input should be a valid dictionary"})
		return nil, nil
	}
	data := make(map[string][]byte, len(folder))
	for _, path := range slices.Sorted(maps.Keys(folder)) {
		switch v := folder[path].(type) {
		case []byte:
			data[path] = v
		case files.FileInput:
			data[path] = v.Data
		case []any:
			httpserver.WriteError(w, 422, "invalid_param", path+": given more than once")
			return nil, nil
		default:
			httpserver.ValidationFailed(w, httpserver.InvalidInput{Type: "is_instance_of", Loc: []any{"files", path}, Message: "Input should be an uploaded file"})
			return nil, nil
		}
	}
	archive, err := domain.PackFolder(data, l)
	var path *domain.FolderPathError
	var failure *domain.Failure
	switch {
	case errors.As(err, &path):
		detail := httpserver.InvalidInput{Type: path.Reason, Loc: []any{path.Path}, Message: path.Message}
		httpserver.WriteJSON(w, 400, map[string]any{"status": 400, "code": "skill_package_invalid", "message": path.Error(), "details": []any{detail}})
		return nil, nil
	case errors.As(err, &failure):
		httpserver.WriteError(w, failure.Status, failure.Code, failure.Message)
		return nil, nil
	}
	return archive, err
}

func (a API) openImport(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	l := a.Store.Limits
	parts := l.Entries + 2
	b, ok := httpserver.ReadOpenFolder(w, r, "SkillImportPayload", "files", l.Archive+int64(parts)*1024, parts)
	if !ok {
		return nil
	}
	value, _ := b.Take("files", true)
	id := b.String("skill_id", false, 0)
	if id != nil && uuid.Validate(*id) != nil {
		b.Reject("skill_id", "uuid_parsing", "Input should be a valid UUID")
	}
	hash := b.String("draft_hash", false, 0)
	var expected *int64
	if hash != nil {
		number, err := strconv.ParseInt(*hash, 10, 64)
		if err != nil || strings.Trim(*hash, "0123456789") != "" {
			b.Reject("draft_hash", "string_pattern_mismatch", "String should match pattern '^[0-9]+$'")
		} else if id == nil {
			b.Reject("draft_hash", "value_error", "Value error, draft_hash only applies to an overwrite; give skill_id too")
		} else {
			expected = &number
		}
	}
	if !b.Valid(w) {
		return nil
	}
	inputs := datasets.TransferInputs{Owner: sc.Account, Transfers: a.Transfers}
	defer inputs.Close()
	value, err := inputs.Resolve(r.Context(), value, true)
	if err != nil {
		return transferFailure(w, err)
	}
	data, err := openFolder(w, value, l)
	if err != nil || data == nil {
		return err
	}
	status := 201
	var d domain.Draft
	if id == nil {
		d, err = a.Store.Import(r.Context(), sc, data)
	} else {
		status = 200
		d, err = a.Store.Overwrite(r.Context(), sc, uuid.MustParse(*id).String(), expected, data)
	}
	if err != nil {
		return err
	}
	count := 0
	for _, f := range d.Files {
		if f.Kind == "file" {
			count++
		}
	}
	next := hint("Publish so agents use it", "publish.skill", map[string]any{"workspace_id": sc.Tenant, "skill_id": d.ID})
	return send(w, status, map[string]any{"id": d.ID, "name": d.Name, "draft_hash": strconv.FormatInt(d.Updated, 10), "file_count": count, "hints": []any{next}}, nil)
}
