package transport

import (
	"context"
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func productReason(err error) *identity.Rejection {
	var status domain.SpaceRejection
	if errors.As(err, &status) {
		switch status {
		case 400:
			return domain.ErrProductRequest
		case 403:
			return domain.ErrProductAccess
		case 404:
			return identity.Reject(404, "knowledge_fs_resource_not_found", "Agent Knowledge Base resource was not found.")
		case 409:
			return domain.ErrProductConflict
		case 413:
			return identity.Reject(413, "knowledge_fs_request_too_large", "Agent Knowledge Base request is too large.")
		case 429:
			return identity.Reject(429, "knowledge_fs_rate_limit_exceeded", "Agent Knowledge Base request rate limit exceeded.")
		case 503:
			return domain.ErrProductOperation
		case 504:
			return identity.Reject(504, "knowledge_fs_timeout", "Agent Knowledge Base request timed out.")
		default:
			return identity.Reject(422, "knowledge_fs_request_rejected", "Agent Knowledge Base request was rejected.")
		}
	}
	if errors.Is(err, domain.ErrRetrieval) || errors.Is(err, context.DeadlineExceeded) {
		return domain.ErrProductUpstream
	}
	return nil
}

func writeProductError(w http.ResponseWriter, err error) {
	reason := productReason(err)
	if reason == nil {
		writeError(w, err)
		return
	}
	var failure *domain.ProductFailure
	if !errors.As(err, &failure) || failure.Details == nil {
		writeError(w, reason)
		return
	}
	// Only the public projection from ProductError can reach either field.
	httpserver.WriteJSON(w, reason.Status, object{"code": reason.Code, "message": failure.Details["message"], "status": reason.Status, "details": failure.Details, "failure": failure.Details})
}

// Service API uses 502 for transport/response failures, exposes sanitized
// violations, and keeps only the legacy failure field.
func writeServiceProductError(w http.ResponseWriter, err error) {
	reason := productReason(err)
	if reason == nil {
		if errors.Is(err, domain.ErrProductUpstream) {
			reason = domain.ErrProductUpstream
		} else {
			writeError(w, err)
			return
		}
	}
	status := reason.Status
	if reason == domain.ErrProductUpstream {
		status = 502
	}
	payload := object{"code": reason.Code, "status": status, "message": reason.Message}
	var failure *domain.ProductFailure
	if errors.As(err, &failure) {
		if failure.Details != nil {
			payload["failure"] = failure.Details
			payload["message"] = failure.Details["message"]
		}
		if len(failure.Violations) > 0 {
			payload["violations"] = failure.Violations
		}
	}
	httpserver.WriteJSON(w, status, payload)
}
