package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) generateFragment(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	var raw json.RawMessage
	if !httpserver.DecodeJSON(w, r, &raw, 16<<20) {
		return
	}
	input, err := fragment.DecodeRequest(raw)
	if err != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil && fields != nil {
			missing := []string{}
			for _, key := range []string{"instruction", "nodes", "origin", "links"} {
				if _, ok := fields[key]; !ok {
					missing = append(missing, key)
				}
			}
			if len(missing) > 0 {
				httpserver.MissingFields(w, missing...)
				return
			}
		}
		invalidGeneration(w)
		return
	}
	model, err := a.Service.FragmentModel(r.Context(), p, mode)
	if err != nil {
		reject(w, err)
		return
	}
	stream, err := sse.NewWriter(w)
	if err != nil {
		reject(w, err)
		return
	}
	var disconnected error
	err = a.Service.GenerateFragment(r.Context(), model, input, func(event provider.Object) error {
		disconnected = stream.WriteData(event)
		return disconnected
	})
	if err == nil || disconnected != nil || r.Context().Err() != nil {
		return
	}
	// Provider failures may contain private prompts or upstream diagnostics.
	// Only the editor's bounded validation messages can be shown to Studio.
	failure := &usecase.FragmentError{Message: "The model invocation failed."}
	var rejected *usecase.FragmentError
	if errors.As(err, &rejected) {
		failure = rejected
	}
	_ = stream.WriteData(provider.Object{"event": "error", "message": failure.Message, "repairable": failure.Repairable})
}
