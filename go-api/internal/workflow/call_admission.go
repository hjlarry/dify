package workflow

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) OpenCalls(ctx context.Context, capability, run string) (domain.CallParent, error) {
	if s.Providers == nil || s.Providers.Auth == nil {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	id, native, err := domain.VerifyCallCapability(s.Providers.Auth.Config.SecretKey, capability, run)
	if err != nil {
		return domain.CallParent{}, err
	}
	return s.Runs.BindCallRun(ctx, id, native)
}

func (s *Service) limits() usecase.CallLimits {
	if s.CallLimits.Timeout == 0 {
		return usecase.DefaultCallLimits()
	}
	return s.CallLimits
}

type callSelection struct {
	rootApp  string
	release  domain.CallRelease
	plan     *domain.TemporaryConfig
	files    []engine.File
	snapshot string
}

func (s *Service) selectCall(ctx context.Context, p domain.CallParent, t domain.CallTarget, pin string, refs []string) (callSelection, error) {
	return s.selectCallWithPolicy(ctx, s.callPolicy(), p, t, pin, refs)
}

func (s *Service) selectCallWithPolicy(ctx context.Context, policy usecase.CallPolicy, p domain.CallParent, t domain.CallTarget, pin string, refs []string) (callSelection, error) {
	var v callSelection
	actor, err := policy.Parent(ctx, p)
	if err != nil {
		return v, err
	}
	v.rootApp = actor.RootApp
	switch t.Kind {
	case "dify", "external":
		if t.ID == p.Agent {
			return v, domain.CallError("self_reference")
		}
		if !slices.Contains(p.Config.Targets, t) {
			return v, domain.CallError("target_not_configured")
		}
		v.release, err = policy.Resolve(ctx, p, actor, t, pin)
		if err != nil {
			return v, err
		}
		if t.Kind == "external" && len(refs) != 0 {
			return v, domain.CallError("external_material_policy_unavailable")
		}
		v.snapshot = v.release.Snapshot
	case "temporary":
		if !p.Config.Temporary {
			return v, domain.ErrCallTemporary
		}
		if pin == "" {
			pin = p.ID
		}
		capture, err := s.Runs.OriginalCallPlan(ctx, p, pin)
		if err != nil {
			return v, err
		}
		data, err := adapter.OpenTemporaryPlan(s.Providers.Auth.Config.SecretKey, p.Tenant, pin, capture)
		if err != nil {
			return v, err
		}
		v.plan, err = domain.ParseTemporaryConfig(capture.Snapshot, data)
		if err != nil {
			return v, err
		}
		v.snapshot = pin
	default:
		return v, domain.ErrTargetForbidden
	}
	if v.snapshot == "" || pin != "" && v.snapshot != pin {
		return v, domain.ErrCallPin
	}
	v.files, err = s.callMaterials(ctx, p, refs, t.Kind == "temporary" || v.release.SupportsFiles())
	return v, err
}

func (s *Service) SubmitCall(ctx context.Context, p domain.CallParent, r domain.CallRequest) (domain.CallReceipt, error) {
	a, err := r.Prepare()
	if err != nil {
		return domain.CallReceipt{}, err
	}
	prior, pin, err := s.Runs.PreflightCall(ctx, p, a)
	if err != nil || prior.ID != "" {
		return prior, err
	}
	if _, err = s.selectCall(ctx, p, a.Target, pin, a.Materials); err != nil {
		// A concurrent identical submission may have won before a policy
		// change. Return its receipt without admitting any further work.
		if receipt, _, lookup := s.Runs.PreflightCall(ctx, p, a); lookup == nil && receipt.ID != "" {
			return receipt, nil
		}
		var reason domain.CallError
		if errors.As(err, &reason) {
			return domain.CallReceipt{}, reason
		}
		return domain.CallReceipt{}, domain.ErrCallPolicy
	}
	return s.Runs.AdmitCall(ctx, p, a, pin, s.limits().Timeout)
}

func (s *Service) SupplementCall(ctx context.Context, p domain.CallParent, id string, post domain.CallPost) (int32, error) {
	if len(post.Materials) > 0 {
		if _, _, err := post.Fingerprint(); err != nil {
			return 0, err
		}
		r, _, err := s.Runs.QueryCall(ctx, p, id, 0)
		if err != nil {
			return 0, err
		}
		if _, err = s.selectCall(ctx, p, r.Target, r.Snapshot, post.Materials); err != nil {
			return 0, err
		}
	}
	return s.Runs.SupplementCall(ctx, p, id, post)
}

// ExternalCallGrant reloads the original parent and its actor for both durable
// registration and the actual send. No user-supplied scope can replace it.
func (s *Service) ExternalCallGrant(ctx context.Context, id string) (string, error) {
	w, err := s.Runs.InspectCall(ctx, id)
	if err != nil {
		return "", err
	}
	r := w.Record
	if w.Inactive || w.Token == "" || r.Target.Kind != "external" || !r.Terminal.IsZero() || !r.StopRequested.IsZero() ||
		!(w.SubmissionAllowed(time.Now()) || r.Status == "running" && r.Execution == id && time.Now().Before(r.Deadline)) {
		return "", domain.ErrCallInactive
	}
	selected, err := s.selectCall(ctx, w.Parent, r.Target, r.Snapshot, r.Materials)
	return selected.rootApp, err
}
