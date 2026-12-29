package usecase

import (
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func Failure(err error) *identity.Rejection {
	var failure *identity.Rejection
	switch {
	case errors.As(err, &failure):
		return failure
	case errors.Is(err, domain.ErrNoRun):
		return identity.Reject(404, "not_found", "Workflow run not found")
	case errors.Is(err, domain.ErrNoWorkflow):
		return identity.Reject(400, "invalid_param", "Workflow not published")
	case errors.Is(err, domain.ErrTriggerEntry):
		return identity.Reject(403, "trigger_workflow_service_mode_unavailable", domain.ErrTriggerEntry.Error())
	case errors.Is(err, domain.ErrActiveLimit):
		return identity.Reject(429, "too_many_requests", "Too many concurrent requests. Please try again later.")
	case errors.Is(err, ErrPinnedVersion):
		return identity.Reject(403, "workflow_version_execution_not_allowed", "Workflow version execution is not available on your current plan. Please upgrade to a paid plan.")
	case errors.Is(err, commercial.ErrQuotaExceeded):
		return identity.Reject(429, "rate_limit_error", "Workflow execution quota exceeded.")
	default:
		return identity.Reject(500, "internal_server_error", "Internal Server Error")
	}
}

func FormFailure(id string, err error) error {
	switch {
	case errors.Is(err, domain.ErrFormSubmitted):
		return identity.Reject(412, "human_input_form_submitted", "This form has already been submitted by another user, form_id="+id)
	case errors.Is(err, domain.ErrFormExpired):
		return identity.Reject(412, "human_input_form_expired", "This form has expired, form_id="+id)
	case errors.Is(err, domain.ErrNoForm):
		return identity.Reject(404, "not_found", "Form not found")
	case errors.Is(err, domain.ErrFormData):
		return identity.Reject(400, "invalid_form_data", strings.TrimPrefix(err.Error(), domain.ErrFormData.Error()+": "))
	default:
		return err
	}
}
