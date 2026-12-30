package transport

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type SpacePublisher interface {
	Ready(context.Context) error
	Publish(context.Context, domain.SpacePublication) error
}

func unavailablePublisher(w http.ResponseWriter) {
	httpserver.WriteError(w, 503, "service_unavailable", "KnowledgeFS background publication is unavailable")
}

func (a API) spacePublisherHealth(w http.ResponseWriter, r *http.Request) {
	if a.Background == nil || a.Background.Ready(r.Context()) != nil {
		unavailablePublisher(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a API) spacePublish(w http.ResponseWriter, r *http.Request) {
	const limit = domain.SpaceFrameBytes
	var data []byte
	var err error
	if r.ContentLength <= limit {
		data, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
	}
	if r.ContentLength > limit || len(data) > limit {
		httpserver.WriteError(w, 413, "request_entity_too_large", "KnowledgeFS background locator is too large")
		return
	}
	job, parseErr := domain.ParseSpacePublication(data)
	if err != nil || parseErr != nil {
		httpserver.WriteError(w, 400, "bad_request", "Invalid KnowledgeFS background locator")
		return
	}
	if a.Background == nil {
		unavailablePublisher(w)
		return
	}
	err = a.Background.Publish(r.Context(), job)
	switch {
	case errors.Is(err, domain.ErrSpaceSchedule):
		httpserver.WriteError(w, 400, "bad_request", "Invalid KnowledgeFS background schedule")
	case err != nil:
		unavailablePublisher(w)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}
