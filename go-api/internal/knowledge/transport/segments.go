package transport

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"net/http"
	"strconv"
	"strings"
)

const segments = doc + "/segments"
const segment = segments + "/{segment}"
const children = segment + "/child_chunks"
const child = children + "/{child}"

func (a API) segments(mux *http.ServeMux) {
	a.both(mux, "GET", segments, "dataset_readonly", a.listSegments)
	a.both(mux, "GET", children, "dataset_readonly", a.listSegments)
	a.handle(mux, "GET", service+segment, "", false, a.listSegments)
	const edit = "dataset_edit"
	a.handle(mux, "POST", console+segments+"/batch_import", edit, false, a.consoleStorage(true, a.importCSV))
	a.handle(mux, "GET", console+"/batch_import_status/{job}", "", false, a.importStatus)
	a.handle(mux, "POST", console+doc+"/segment", edit, false, a.consoleStorage(true, a.addSegments))
	a.handle(mux, "POST", service+segments, "", false, a.addSegments)
	a.handle(mux, "POST", service+segment, "", false, a.editSegment)
	a.handle(mux, "PATCH", console+segment, edit, false, a.consoleStorage(false, a.editSegment))
	a.handle(mux, "PATCH", console+doc+"/segment/{action}", edit, false, a.consoleStorage(false, a.toggleSegments))
	a.handle(mux, "DELETE", console+segments, edit, false, a.toggleSegments)
	a.both(mux, "DELETE", segment, edit, a.toggleSegments)
	a.both(mux, "POST", children, edit, a.consoleStorage(true, a.changeChildren))
	a.handle(mux, "PATCH", console+children, edit, false, a.consoleStorage(false, a.changeChildren))
	a.both(mux, "PATCH", child, edit, a.consoleStorage(false, a.changeChildren))
	a.both(mux, "DELETE", child, edit, a.changeChildren)
}
func segmentRef(r *http.Request, s domain.Scope) domain.SegmentRef {
	return domain.SegmentRef{Scope: s, Document: r.PathValue("document"), Segment: r.PathValue("segment"), Child: r.PathValue("child")}
}
func (a API) listSegments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	page, err := pageFilter(r, 20, 100)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := domain.SegmentFilter{FilterPage: page, Statuses: q["status"]}
	if !s.Service() {
		f.Enabled = strings.ToLower(q.Get("enabled"))
		if raw := q.Get("hit_count_gte"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil {
				return domain.Invalid("Invalid hit_count_gte.")
			}
			f.Hits = int32(n)
		}
	}
	out, err := a.Service.ListSegments(r.Context(), segmentRef(r, s), f, strings.HasSuffix(r.URL.Path, "/child_chunks"))
	return respond(w, 200, out, err)
}

func (a API) addSegments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var payload struct {
		Segments []domain.SegmentInput `json:"segments"`
	}
	if s.Service() {
		if !httpserver.DecodeJSON(w, r, &payload, maxBody) {
			return nil
		}
	} else {
		var item domain.SegmentInput
		if !httpserver.DecodeJSON(w, r, &item, maxBody) {
			return nil
		}
		payload.Segments = []domain.SegmentInput{item}
	}
	result, err := a.Service.ChangeSegments(r.Context(), segmentRef(r, s), domain.SegmentChange{Kind: "create", Inputs: payload.Segments})
	return respond(w, 200, result, err)
}

func (a API) editSegment(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var item domain.SegmentInput
	if s.Service() {
		var body struct {
			Item *domain.SegmentInput `json:"segment"`
		}
		if !httpserver.DecodeJSON(w, r, &body, maxBody) {
			return nil
		}
		if body.Item == nil {
			return domain.Invalid("Segment is required.")
		}
		item = *body.Item
	} else {
		if !httpserver.DecodeJSON(w, r, &item, maxBody) {
			return nil
		}
		if item.Content == nil {
			return domain.Invalid("Content is required.")
		}
		item.Enabled = nil
	}
	response, err := a.Service.ChangeSegments(r.Context(), segmentRef(r, s), domain.SegmentChange{Kind: "update", Inputs: []domain.SegmentInput{item}})
	return respond(w, 200, response, err)
}
func (a API) toggleSegments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	kind, status := r.PathValue("action"), 200
	if r.Method == "DELETE" {
		kind, status = "delete", 204
	} else if kind != "enable" && kind != "disable" {
		return domain.InvalidAction("Invalid action.")
	}
	result, err := a.Service.ChangeSegments(r.Context(), segmentRef(r, s), domain.SegmentChange{Kind: kind, IDs: r.URL.Query()["segment_id"]})
	return respond(w, status, result, err)
}
func (a API) changeChildren(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	ref := segmentRef(r, s)
	var c domain.SegmentChange
	status := 200
	switch {
	case r.Method == "DELETE":
		c.Kind, status = "child-delete", 204
	case r.Method == "PATCH" && ref.Child == "":
		var payload struct {
			Chunks []domain.ChildInput `json:"chunks"`
		}
		if !httpserver.DecodeJSON(w, r, &payload, maxBody) {
			return nil
		}
		if payload.Chunks == nil {
			return domain.Invalid("Child chunks are required.")
		}
		c.Kind, c.Children = "child-replace", payload.Chunks
	default:
		var input domain.ChildInput
		if !httpserver.DecodeJSON(w, r, &input, maxBody) {
			return nil
		}
		input.ID = ref.Child
		c.Kind = "child-create"
		if ref.Child != "" {
			c.Kind = "child-update"
		}
		c.Children = []domain.ChildInput{input}
	}
	result, err := a.Service.ChangeSegments(r.Context(), ref, c)
	return respond(w, status, result, err)
}

func (a API) importCSV(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var body struct {
		ID string `json:"upload_file_id"`
	}
	if !httpserver.DecodeJSON(w, r, &body, maxBody) {
		return nil
	}
	if uuid.Validate(body.ID) != nil {
		return domain.ErrFile
	}
	id, err := a.Service.Store.EnqueueCSV(r.Context(), segmentRef(r, s), body.ID)
	return respond(w, 200, object{"job_id": id, "job_status": "waiting"}, err)
}
func (a API) importStatus(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	result, err := a.Service.CSVStatus(r.Context(), s, r.PathValue("job"))
	return respond(w, 200, result, err)
}
