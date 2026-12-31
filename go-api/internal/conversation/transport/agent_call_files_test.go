package transport

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Both Agent ticket endpoints and /files/agent-call use these HTTP errors.
func TestCallFileErrors(t *testing.T) {
	for _, tc := range []struct {
		err           error
		status        int
		code, message string
	}{
		{domain.ErrInvalid, 400, "bad_request", "The browser (or proxy) sent a request that this server could not understand."},
		{crypto.ErrTicketExpired, 410, "gone", "link_expired"},
		{run.CallError("file_deleted"), 404, "not_found", "file_deleted"},
		{run.ErrMaterialMissing, 404, "not_found", "file_deleted"},
		{run.ErrMaterialSize, 413, "request_entity_too_large", "material_size_exceeded"},
		{run.ErrMaterialType, 415, "unsupported_media_type", "material_type_not_supported"},
		{run.CallError("invalid_filename"), 400, "bad_request", "invalid_filename"},
		{run.ErrMaterialReference, 400, "bad_request", "invalid_material_reference"},
		{domain.ErrFileAccess, 403, "forbidden", "permission_denied"},
	} {
		w := httptest.NewRecorder()
		callFileError(w, fmt.Errorf("internal context: %w", tc.err))
		var got struct {
			Code, Message string
			Status        int
		}
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != tc.status || got.Status != tc.status || got.Code != tc.code || got.Message != tc.message {
			t.Errorf("%v: %d %s", tc.err, w.Code, w.Body)
		}
	}
}
