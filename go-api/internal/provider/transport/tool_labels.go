package transport

import (
	_ "embed"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The localized labels and inline SVGs are the ordered 1.21.1
// default_tool_labels collection from core/tools/entities/values.py.
//
//go:embed tool_labels.json
var labelsJSON []byte

func (a API) toolLabels(w http.ResponseWriter, r *http.Request, _ domain.Scope) error {
	if err := a.Service.Auth.CheckLicense(r.Context()); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write(labelsJSON)
	return err
}
