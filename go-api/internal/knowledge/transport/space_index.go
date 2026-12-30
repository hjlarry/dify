package transport

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func spaceDeadline(r *http.Request) (int64, bool) {
	headers := r.Header.Values("X-Knowledge-FS-Deadline-Ms")
	if len(headers) == 0 {
		return 0, true
	}
	v := headers[0]
	if len(headers) != 1 || len(v) > 16 || strings.Trim(v, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n > 0 && n <= domain.MaxSpaceTime
}

func (a API) spaceIndex(text bool) http.HandlerFunc {
	kind := "vector"
	if text {
		kind = "full-text"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		const limit = domain.SpaceIndexBytes
		var data []byte
		var err error
		if r.ContentLength <= limit {
			data, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
		}
		if r.ContentLength > limit || len(data) > limit {
			httpserver.WriteError(w, 413, "request_entity_too_large", "The data value transmitted exceeds the capacity limit.")
			return
		}
		req, parseErr := domain.ParseSpaceRequest(data, text)
		if err != nil || parseErr != nil {
			httpserver.WriteError(w, 400, "bad_request", "Invalid KnowledgeFS "+kind+" operation")
			return
		}
		var deadline int64
		if req.Operation == "search" {
			var ok bool
			if deadline, ok = spaceDeadline(r); !ok {
				httpserver.WriteError(w, 400, "bad_request", "Invalid KnowledgeFS "+kind+" deadline")
				return
			}
		}
		if text {
			const header = "X-Knowledge-FS-Request-Id"
			id := r.Header.Get(header)
			if parsed, e := uuid.Parse(id); e != nil || parsed.String() != id {
				id = uuid.NewString()
			}
			w.Header().Set(header, id)
		}
		out, err := a.Service.SpaceIndex(r.Context(), req, deadline)
		var quota domain.VectorLimit
		switch {
		case err == nil:
			httpserver.WriteJSON(w, 200, out)
		case errors.Is(err, domain.ErrVectorPending):
			w.Header().Set("Retry-After", "5")
			message := "KnowledgeFS vector backend is being provisioned"
			if text {
				message = "KnowledgeFS full-text index is being initialized"
			}
			httpserver.WriteError(w, 503, "service_unavailable", message)
		case !text && errors.As(err, &quota):
			httpserver.WriteError(w, 413, "vector_space_quota_exceeded", quota.Error())
		case !text && (errors.Is(err, domain.ErrVectorUsage) || errors.Is(err, domain.ErrVectorReservation)):
			httpserver.WriteError(w, 503, "vector_space_quota_unavailable", err.Error())
		default:
			httpserver.WriteError(w, 503, "service_unavailable", "KnowledgeFS "+kind+" backend is unavailable")
		}
	}
}
