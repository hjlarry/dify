package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

// Existing invocations may finish after collection of new runs is disabled.
// Authenticate the runtime before reading or validating its request.
func (a API) RegisterTraceBatches(mux *http.ServeMux, key string, limits config.Tracing) {
	mux.HandleFunc("POST /inner/api/agent/tracing/batches", httpserver.PluginInner(key, func(w http.ResponseWriter, r *http.Request) {
		limit := int64(limits.BatchMaxBytes)
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		dec.UseNumber()
		var doc map[string]any
		err := dec.Decode(&doc)
		if err == nil {
			if tail := dec.Decode(new(any)); tail != io.EOF {
				err = domain.InvalidTraceBatch
				if tail != nil {
					err = tail
				}
			}
		}
		var large *http.MaxBytesError
		if r.ContentLength > limit || errors.As(err, &large) {
			httpserver.WriteError(w, 413, "request_entity_too_large", "The data value transmitted exceeds the capacity limit.")
			return
		}
		if err != nil {
			traceBatchFailure(w, domain.InvalidTraceBatch)
			return
		}
		batch, err := domain.ParseTraceBatch(doc)
		if err == nil {
			err = a.Service.Apps.IngestTrace(r.Context(), batch, limits.MaxSpans, limits.MaxBytes)
		}
		if err != nil {
			traceBatchFailure(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, domain.View{"result": "success", "batch_id": batch.ID, "accepted_spans": len(batch.Spans)})
	}))
}

func traceBatchFailure(w http.ResponseWriter, err error) {
	var failure domain.TraceBatchError
	if !errors.As(err, &failure) {
		fail(w, err)
		return
	}
	status, code := 400, "bad_request"
	switch failure {
	case domain.TraceBatchMissing, domain.TraceOwnerMissing, domain.TraceInvocationMissing:
		status, code = 404, "not_found"
	case domain.TraceBatchConflict, domain.TraceCollectionClosed, domain.TraceIDMismatch:
		status, code = 409, "conflict"
	case domain.TracePayloadLimit:
		status, code = 413, "request_entity_too_large"
	}
	httpserver.WriteError(w, status, code, failure.Error())
}
