package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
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
