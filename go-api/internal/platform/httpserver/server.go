package httpserver

import (
	"bytes"
	"encoding/json"
	"net/http"
)

// ErrorResponse matches Dify 1.21.1's wire error schema in api/libs/external_api.py.
type ErrorResponse struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Status  int            `json:"status"`
	Params  string         `json:"params,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// WriteJSON encodes payload as UTF-8 JSON with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// WriteAccessError mirrors controllers/common/access_response.py. Public
// admission failures have a byte-level contract separate from ordinary JSON.
func WriteAccessError(w http.ResponseWriter, status int, code, message string) {
	WriteAccessJSON(w, status, ErrorResponse{Code: code, Message: message, Status: status})
}

// WriteAccessJSON preserves the public error wire contract for different protocols.
func WriteAccessJSON(w http.ResponseWriter, status int, payload any) {
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bytes.TrimSuffix(body.Bytes(), []byte{'\n'}))
}

// WriteError writes a Dify 1.21.1-compatible JSON error response.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, ErrorResponse{
		Code:    code,
		Message: message,
		Status:  status,
	})
}

// NewMux constructs the base HTTP router with storage-independent liveness endpoints.
func NewMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{
			"pid":    "go-api",
			"status": "ok",
		})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	return mux
}
