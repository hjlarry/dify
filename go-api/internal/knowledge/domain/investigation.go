package domain

import (
	"context"
	"errors"
	"regexp"
	"unicode/utf8"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrInvalidReport         = identity.Reject(400, "KNOWLEDGE_INVALID_REQUEST", "Invalid investigation.")
	ErrUnboundSpace          = identity.Reject(403, "KNOWLEDGE_SCOPE_MISMATCH", "Investigation contains an unbound space.")
	ErrReportRevoked         = identity.Reject(403, "KNOWLEDGE_SCOPE_CHANGED", "Investigation authorization changed.")
	ErrInvestigationRejected = errors.New("knowledge investigation rejected")
	fingerprintPattern       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// SpaceAttempt is an observation recorded by the Agent Stub. Only bounded
// evidence and receipt IDs may cross this boundary, never transport plans.
type SpaceAttempt struct {
	ID          string   `json:"command_id"`
	Control     string   `json:"control_space_id"`
	Command     string   `json:"command"`
	Query       string   `json:"query"`
	Path        string   `json:"path"`
	Outcome     string   `json:"outcome"`
	Code        *string  `json:"code"`
	Started     *int64   `json:"started_at_ms"`
	Elapsed     *int64   `json:"elapsed_ms"`
	Count       int64    `json:"result_count"`
	Truncated   bool     `json:"truncated"`
	Delivered   bool     `json:"delivered"`
	Evidence    string   `json:"evidence"`
	Receipts    []string `json:"receipt_ids"`
	Fingerprint *string  `json:"authorization_fingerprint"`
	Trace       *string  `json:"trace_id"`
}

func (a SpaceAttempt) Valid() bool {
	if uuid.Validate(a.ID) != nil || uuid.Validate(a.Control) != nil || !ValidSpaceCommand(a.Command) || a.Command == "spaces" || a.Command == "capabilities" {
		return false
	}
	if a.Started == nil || a.Elapsed == nil || *a.Started < 0 || *a.Elapsed < 0 || a.Count < 0 || a.Outcome != "evidence" && a.Outcome != "empty" && a.Outcome != "error" {
		return false
	}
	if utf8.RuneCountInString(a.Query) > 4000 || utf8.RuneCountInString(a.Path) > 4096 || utf8.RuneCountInString(a.Evidence) > 2000 || a.Code != nil && utf8.RuneCountInString(*a.Code) > 120 || a.Trace != nil && utf8.RuneCountInString(*a.Trace) > 512 {
		return false
	}
	if len(a.Receipts) > 50 || a.Fingerprint != nil && !fingerprintPattern.MatchString(*a.Fingerprint) {
		return false
	}
	for _, id := range a.Receipts {
		if !receiptID.MatchString(id) {
			return false
		}
	}
	return true
}

type SpaceReport struct {
	ID       string         `json:"investigationId"`
	Query    string         `json:"query"`
	Answer   string         `json:"answer"`
	Status   string         `json:"status"`
	Attempts []SpaceAttempt `json:"attempts"`
}

func (r SpaceReport) Valid(control string) bool {
	if uuid.Validate(r.ID) != nil || !ValidInvestigation(r.Query, r.Answer, r.Status) || len(r.Attempts) < 1 || len(r.Attempts) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, a := range r.Attempts {
		if !a.Valid() || a.Control != control || seen[a.ID] {
			return false
		}
		seen[a.ID] = true
	}
	return true
}
func ValidInvestigation(query, answer, status string) bool {
	return utf8.RuneCountInString(query) <= 8000 && utf8.RuneCountInString(answer) <= 12000 && (status == "completed" || status == "interrupted")
}

type SendInvestigation func(context.Context, SpaceGrant, SpaceReport) error
