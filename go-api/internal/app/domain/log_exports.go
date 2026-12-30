package domain

import (
	"context"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrExportScope       = identity.Reject(400, "invalid_param", "Invalid log export result scope.")
	ErrExportForbidden   = identity.Reject(403, "forbidden", "You don't have the permission to access the requested resource.")
	ErrExportPaid        = identity.Reject(403, "paid_plan_required", "This feature requires a paid plan.")
	ErrExportUnavailable = identity.Reject(503, "service_unavailable", "Log exports are temporarily unavailable.")
)

type ExportTarget struct{ App, Name, Mode, MailName string }
type ExportResult struct {
	Kind    string     `json:"kind"`
	Target  string     `json:"app_id"`
	Name    string     `json:"app_name"`
	Task    string     `json:"task_id"`
	Status  string     `json:"status"`
	Expires time.Time  `json:"expires_at"`
	Start   *time.Time `json:"start"`
	End     *time.Time `json:"end"`
}

type ExportPage struct {
	Results []ExportResult `json:"results"`
	Active  bool           `json:"has_active"`
	Next    *int           `json:"next_offset"`
}

type ExportQueue interface {
	ExportTenants(ctx context.Context, cursor uint64) ([]string, uint64, error)
	ClaimExport(ctx context.Context, tenant string) (ExportTask, error)
	RenewExport(ctx context.Context, t ExportTask, progress ExportProgress) (bool, error)
	FinishExport(ctx context.Context, t ExportTask, ready bool) (ExportTask, error)
}

type ExportCounts struct{ Logs, Rows int64 }

// Pass a nil visitor to count the matching logs without reading their
// payloads. A nil result indicates that the preview timed out.
type ExportVisitor func(LogRow) error

type ExportResults interface {
	AgentExport(ctx context.Context, sc Scope, f LogSelection, visit ExportVisitor) error
	AgentPreview(ctx context.Context, sc Scope, f LogSelection) (*ExportCounts, error)
	ConversationExport(ctx context.Context, sc Scope, mode string, f ExportFilters, visit ExportVisitor) (*ExportCounts, error)
	WorkflowExport(ctx context.Context, sc Scope, f ExportFilters, visit ExportVisitor) (*ExportCounts, error)
	ExportQueue
	ChangeExportMail(ctx context.Context, t ExportTask, op, token string) (string, *time.Time, error)
	CancelExport(ctx context.Context, t ExportTask, account string) (ExportTask, error)
	SaveExport(ctx context.Context, task ExportTask, retryOf string) error
	GetExport(ctx context.Context, scope Scope, kind, target, task string) (ExportTask, error)
	LatestExport(ctx context.Context, scope Scope, kind, target string) (*ExportTask, error)
	ExportTarget(ctx context.Context, scope Scope, kind, target string) (ExportTarget, error)
	ListExportResults(ctx context.Context, scope Scope, offset int) (ExportPage, error)
	DismissExport(ctx context.Context, scope Scope, kind, target, task string) error
}
