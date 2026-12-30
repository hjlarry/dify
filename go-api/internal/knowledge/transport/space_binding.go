package transport

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) spaceBinding(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.BindingKey == nil {
		httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
		return
	}
	const limit = domain.SpaceBindingBytes
	var raw []byte
	var err error
	if r.ContentLength <= limit {
		raw, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
	}
	if r.ContentLength > limit || len(raw) > limit {
		httpserver.WriteError(w, 413, "request_entity_too_large", "The data value transmitted exceeds the capacity limit.")
		return
	}
	var req domain.SpaceBindingRequest
	var sealed string
	var quota domain.VectorLimit
	sig := r.Header.Values("X-Knowledge-FS-Signature")
	if err != nil || len(sig) != 1 {
		err = domain.ErrSpaceSignature
	} else {
		req, err = a.BindingKey.Authenticate(raw, sig[0], time.Now())
	}
	if err == nil {
		sealed, err = a.Service.SealSpaceBinding(r.Context(), a.BindingKey, req)
	}
	switch {
	case err == nil:
		httpserver.WriteJSON(w, 200, object{"sealed": sealed})
	case errors.Is(err, domain.ErrSpaceSignature):
		httpserver.WriteError(w, 403, "forbidden", "You don't have the permission to access the requested resource. It is either read-protected or not readable by the server.")
	case errors.Is(err, domain.ErrSpaceBinding):
		httpserver.WriteError(w, 400, "bad_request", "Invalid KnowledgeFS tenant binding request")
	case errors.Is(err, domain.ErrBindingAuthUnavailable):
		httpserver.WriteError(w, 503, "service_unavailable", "Tenant binding authorization unavailable")
	case errors.Is(err, domain.ErrVectorPending):
		if req.Create {
			w.Header().Set("Retry-After", "5")
		}
		httpserver.WriteError(w, 503, "service_unavailable", "Tenant cluster is being provisioned")
	case errors.As(err, &quota):
		httpserver.WriteError(w, 413, "request_entity_too_large", "Vector storage quota exceeded")
	case errors.Is(err, domain.ErrVectorUsage) || errors.Is(err, domain.ErrVectorReservation):
		httpserver.WriteError(w, 503, "service_unavailable", "Vector storage admission unavailable")
	default:
		httpserver.WriteError(w, 503, "service_unavailable", "Tenant binding unavailable")
	}
}
