package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type Admissions interface {
	Schedule(context.Context, domain.Execution, int) error
	Scheduled(context.Context, domain.Execution) (bool, error)
	ConfirmCharge(context.Context, domain.Execution) error
}

type Admission struct {
	Store     Admissions
	Cloud     bool
	SaaS      commercial.SaaSPort
	MaxActive int
}

var ErrPinnedVersion = errors.New("this workspace does not support running a pinned workflow version")

func (a Admission) CheckPinned(ctx context.Context, tenant string) error {
	return a.requirePaid(ctx, tenant, ErrPinnedVersion)
}

func (a Admission) CheckMail(ctx context.Context, tenant string) error {
	return a.requirePaid(ctx, tenant, ErrEmailPlan)
}

var ErrEmailPlan = errors.New("Email delivery is not available for current plan.")

func (a Admission) requirePaid(ctx context.Context, tenant string, denied error) error {
	if !a.Cloud {
		return nil
	}
	if a.SaaS == nil {
		return commercial.ErrInvalidQuota
	}
	plans, err := a.SaaS.Plans(ctx, []string{tenant})
	if err != nil {
		return err
	}
	if plans[tenant] == "" || plans[tenant] == "sandbox" {
		return denied
	}
	return nil
}

var ErrTriggerQuota = errors.New("trigger event quota exceeded")

func (a Admission) reserve(ctx context.Context, tenant, resource, request string) (string, error) {
	r, err := a.SaaS.Reserve(ctx, commercial.QuotaRequest{TenantID: tenant, Resource: resource, RequestID: request, Amount: 1})
	if err != nil {
		return "", err
	}
	if !r.Allowed {
		return "", commercial.ErrQuotaExceeded
	}
	if r.ReservationID == "" {
		return "", commercial.ErrInvalidQuota
	}
	return r.ReservationID, nil
}

func (a Admission) Schedule(ctx context.Context, e domain.Execution) error {
	if a.Store == nil || !e.Valid() || e.Reservation != "" || e.TriggerReservation != "" {
		return domain.ErrRunConflict
	}
	if !a.Cloud {
		return a.Store.Schedule(ctx, e, a.MaxActive)
	}
	if a.SaaS == nil {
		return commercial.ErrInvalidQuota
	}
	var err error
	if e.Origin == "trigger" {
		e.TriggerReservation, err = a.reserve(ctx, e.Owner.Tenant, commercial.Trigger, e.Task)
		if errors.Is(err, commercial.ErrQuotaExceeded) {
			return errors.Join(ErrTriggerQuota, err)
		}
		if err != nil {
			return err
		}
	}
	e.Reservation, err = a.reserve(ctx, e.Owner.Tenant, commercial.Workflow, e.Owner.Run)
	if err != nil {
		if e.TriggerReservation == "" {
			return err
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(err, a.SaaS.Release(settle, triggerCharge(e)))
	}
	err = a.Store.Schedule(ctx, e, a.MaxActive)
	// The SQL commit may have succeeded even if the caller has disconnected.
	// Never release the reservation until absence has been confirmed.
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		exists, check := a.Store.Scheduled(settle, e)
		if check != nil {
			return errors.Join(check, err)
		}
		if exists {
			return nil
		}
		err = errors.Join(err, a.SaaS.Release(settle, charge(e)))
		if e.TriggerReservation != "" {
			err = errors.Join(err, a.SaaS.Release(settle, triggerCharge(e)))
		}
		return err
	}
	// The job is durable. If the acknowledgement is lost the worker retries
	// the SAME reservation before executing any part of the graph.
	if err = a.Confirm(settle, domain.Job{Execution: e}); err != nil {
		slog.Warn("workflow admission pending confirmation", "run_id", e.Owner.Run)
	}
	return nil
}

func charge(e domain.Execution) commercial.UsageReport {
	return commercial.UsageReport{TenantID: e.Owner.Tenant, AppID: e.Owner.App, RunID: e.Owner.Run, Resource: commercial.Workflow, ReservationID: e.Reservation}
}

func triggerCharge(e domain.Execution) commercial.UsageReport {
	return commercial.UsageReport{TenantID: e.Owner.Tenant, AppID: e.Owner.App, RunID: e.Task, Resource: commercial.Trigger, ReservationID: e.TriggerReservation}
}

func (a Admission) Confirm(ctx context.Context, j domain.Job) error {
	if j.Admitted {
		return nil
	}
	if j.Reservation == "" {
		if a.Cloud {
			return commercial.ErrInvalidQuota
		}
		return nil
	}
	if !a.Cloud || a.SaaS == nil || a.Store == nil {
		return commercial.ErrInvalidQuota
	}
	if j.Origin == "trigger" {
		if j.TriggerReservation == "" {
			return commercial.ErrInvalidQuota
		}
		t := triggerCharge(j.Execution)
		t.ActualAmount = 1
		if err := a.SaaS.ReportUsage(ctx, t); err != nil {
			return err
		}
	}
	r := charge(j.Execution)
	r.ActualAmount = 1
	if err := a.SaaS.ReportUsage(ctx, r); err != nil {
		return err
	}
	return a.Store.ConfirmCharge(ctx, j.Execution)
}
