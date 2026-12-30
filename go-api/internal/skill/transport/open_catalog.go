package transport

import (
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"

	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func skillRow(s domain.Skill) map[string]any {
	return map[string]any{"id": s.ID, "name": s.Name, "display_name": s.Display, "description": s.Description,
		"icon": s.Icon, "tags": s.Tags, "updated_at": s.Updated, "latest_published_version_id": s.Published}
}
func versionRow(v domain.Version) map[string]any {
	return map[string]any{"id": v.ID, "version_number": v.Number, "version_name": v.Name, "publish_note": v.Note, "created_at": v.Created, "created_by": v.Publisher}
}

func (a API) openList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true, "keyword", "tag")
	if !ok {
		return nil
	}
	q := r.URL.Query()
	if utf8.RuneCountInString(q.Get("keyword")) > 200 {
		httpserver.ValidationFailed(w, httpserver.InvalidInput{Type: "string_too_long", Loc: []any{"keyword"}, Message: "String should have at most 200 characters"})
		return nil
	}
	out, err := a.Store.List(r.Context(), sc, domain.Query{Page: page.Page, Limit: page.Limit, Tags: q["tag"], Keyword: q.Get("keyword")})
	if err != nil {
		return err
	}
	rows := make([]map[string]any, len(out.Data))
	for i, item := range out.Data {
		rows[i] = skillRow(item)
	}
	params := map[string]any{"workspace_id": sc.Tenant}
	if q.Has("tag") {
		params["tag"] = q["tag"]
	}
	if q.Has("keyword") {
		params["keyword"] = q.Get("keyword")
	}
	page.Write(w, "get.skill", params, out.Total, rows)
	return nil
}

func (a API) openDescribe(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	id := r.PathValue("skill_id")
	s, v, err := a.Store.Describe(r.Context(), sc, id)
	if err != nil {
		return err
	}
	out := skillRow(s)
	out["hints"] = []any{}
	out["draft_hash"] = strconv.FormatInt(s.Updated, 10)
	out["latest_version"] = nil
	if v != nil {
		out["latest_version"] = versionRow(*v)
	}
	return send(w, 200, out, nil)
}

func (a API) openVersions(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true)
	if !ok {
		return nil
	}
	id := r.PathValue("skill_id")
	versions, err := a.Store.Versions(r.Context(), sc, id)
	if err != nil {
		return err
	}
	start, end := page.Bounds(len(versions))
	rows := make([]map[string]any, end-start)
	for i, v := range versions[start:end] {
		rows[i] = versionRow(v)
	}
	page.Write(w, "get.skill.version", map[string]any{"workspace_id": sc.Tenant, "skill_id": id}, len(versions), rows)
	return nil
}

func (a API) openExport(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := httpserver.OpenQuery(r)
	vid := q.String("version_id", false, 0)
	if vid != nil && uuid.Validate(*vid) != nil {
		q.Reject("version_id", "uuid_parsing", "Input should be a valid UUID")
	}
	if !q.Valid(w) {
		return nil
	}
	transfer := r.Header.Get("X-Dify-File-Result") == "transfer"
	var base string
	if transfer {
		if a.Transfers == nil {
			httpserver.WriteJSON(w, 503, map[string]any{"code": "file_transfers_disabled", "status": 503, "message": "File transfers are turned off on this server.", "hint": "Ask an admin to turn on OPENAPI_MCP_ENABLED."})
			return nil
		}
		base = httpserver.TransferBase(w, r)
		if base == "" {
			return nil
		}
		release, err := a.Transfers.Hold()
		if err != nil {
			return transferFailure(w, err)
		}
		defer release()
	}
	id := r.PathValue("skill_id")
	var name string
	var data []byte
	var err error
	if vid == nil {
		name, data, err = a.Store.ExportDraft(r.Context(), sc, id)
	} else {
		name, data, err = a.Store.ExportVersion(r.Context(), sc, id, uuid.MustParse(*vid).String())
	}
	if err != nil {
		return err
	}
	if transfer {
		ticket, err := a.Transfers.Park(r.Context(), sc.Account, files.TransferFile{Name: name, Media: "application/zip", Data: data})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		httpserver.WriteJSON(w, 200, map[string]any{"file": map[string]any{
			"id": ticket.ID, "name": ticket.Name, "size": ticket.Size, "sha256": ticket.Digest,
			"download_url":    base + ticket.ID + "?token=" + ticket.Token,
			"download_before": datasets.TransferTime(ticket.LinkExpiry()), "expires_at": datasets.TransferTime(ticket.Expires),
		}})
		return nil
	}
	sendFile(w, r, name, "application/zip", true, data)
	return nil
}

func (a API) openPublish(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	body, ok := httpserver.ReadOpenBody(w, r, "SkillPublishPayload", 1<<20)
	if !ok {
		return nil
	}
	in := domain.VersionEdit{}
	if name := body.String("version_name", false, 128); name != nil {
		in.Name = *name
	}
	in.Note = body.StringDefault("publish_note", "", 1024)
	if !body.Valid(w) {
		return nil
	}
	v, err := a.Store.Publish(r.Context(), sc, r.PathValue("skill_id"), in)
	if err != nil {
		return err
	}
	out := versionRow(v)
	out["hints"] = []any{}
	return send(w, 200, out, nil)
}
