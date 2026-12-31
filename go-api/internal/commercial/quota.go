package commercial

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"
)

const (
	Workflow = "api_rate_limit"
	Trigger  = "trigger_event"
	Credits  = "credit_pool"
	Paid     = "paid"
	Trial    = "trial"
)

var (
	ErrQuotaExceeded      = errors.New("quota exceeded")
	ErrInvalidQuota       = errors.New("invalid quota request")
	ErrSettlementConflict = errors.New("conflicting quota settlement")
)

type QuotaRequest struct {
	TenantID, Resource, RequestID, Bucket string
	Amount                                int64
	Meta                                  map[string]string
}

type Balance struct {
	Quota, Usage, Available, Reserved, ExhaustedAt int64
}

// ExhaustionTime suppresses obsolete timestamps after a top-up or plan change.
func (b Balance) ExhaustionTime() *int64 {
	if b.Quota > 0 && b.Usage >= b.Quota && b.ExhaustedAt > 0 {
		return &b.ExhaustedAt
	}
	return nil
}

func (b Balance) Remaining() int64 {
	if b.Quota == -1 {
		return -1
	}
	return max(0, b.Quota-b.Usage)
}

// A reservation belongs to one operation. The caller keeps RequestID stable
// across deliveries. Billing owns cross-process idempotency.
type Reservation struct {
	mu      sync.Mutex
	port    SaaSPort
	report  UsageReport
	action  string
	settled bool
}

func Reserve(ctx context.Context, port SaaSPort, q QuotaRequest) (*Reservation, error) {
	if q.TenantID == "" || q.RequestID == "" || q.Resource == "" || q.Amount <= 0 {
		return nil, ErrInvalidQuota
	}
	result, err := port.Reserve(ctx, q)
	if err != nil {
		return nil, err
	}
	if !result.Allowed {
		return nil, ErrQuotaExceeded
	}
	return &Reservation{port: port, report: UsageReport{
		TenantID: q.TenantID, Resource: q.Resource, RunID: q.RequestID, ReservationID: result.ReservationID,
		Bucket: q.Bucket, Meta: maps.Clone(q.Meta),
	}}, nil
}

// Commit retains the chosen operation and amount after a lost response.
// Retrying it is safe. Changing it or releasing it could reverse a real debit.
func (r *Reservation) Commit(ctx context.Context, actual int64) error {
	if actual < 0 {
		return ErrInvalidQuota
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.action == "release" || r.action == "commit" && r.report.ActualAmount != actual {
		return ErrSettlementConflict
	}
	if r.settled || r.report.ReservationID == "" {
		return nil
	}
	r.action = "commit"
	r.report.ActualAmount = actual
	if err := r.port.ReportUsage(ctx, r.report); err != nil {
		return err
	}
	r.settled = true
	return nil
}

func (r *Reservation) Refund(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled || r.report.ReservationID == "" {
		return nil
	}
	if r.action == "commit" {
		return ErrSettlementConflict
	}
	r.action = "release"
	if err := r.port.Release(ctx, r.report); err != nil {
		return err
	}
	r.settled = true
	return nil
}

// Admit reserves before acquiring the app limiter and commits as soon as
// the request is admitted. Later execution errors do not reverse admission.
func Admit(ctx context.Context, port SaaSPort, request QuotaRequest, acquire func(context.Context) (func(), error)) (func(), error) {
	r, err := Reserve(ctx, port, request)
	if err != nil {
		return nil, err
	}
	release, err := acquire(ctx)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, errors.Join(err, r.Refund(cleanup))
	}
	if err := r.Commit(ctx, request.Amount); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

type Meter struct {
	Usage     int64 `json:"usage"`
	Limit     int64 `json:"limit"`
	ResetDate int64 `json:"reset_date"`
}

func (e TenantEntitlements) CreditBucket() string {
	if e.Plan == "sandbox" {
		return Trial
	}
	return Paid
}
