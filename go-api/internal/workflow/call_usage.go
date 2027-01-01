package workflow

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// CallUsage follows a native child only after rechecking the reader's
// access to its Agent. No database transaction waits on a remote RBAC check.
func (s *Service) CallUsage(ctx context.Context, origin domain.CallLogOrigin, resolve func(string) (string, error)) (domain.CallInspection, error) {
	var view domain.CallInspection
	apps := map[string]string{}
	seen := map[string]domain.CallLogUsage{}
	pending := []domain.CallLogOrigin{origin}
	for len(pending) > 0 {
		o := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		calls, target, err := s.Runs.LogBranch(ctx, o)
		if err != nil {
			if o != origin && errors.Is(err, domain.ErrNoRun) {
				continue
			}
			return view, err
		}
		if o == origin {
			view.Target = target
		}
		for _, c := range calls {
			if _, ok := seen[c.ID]; ok {
				continue
			}
			seen[c.ID] = c
			if c.ChildAgent == "" {
				continue
			}
			app, ok := apps[c.ChildAgent]
			if !ok {
				app, err = resolve(c.ChildAgent)
				if err != nil {
					return view, err
				}
				apps[c.ChildAgent] = app
			}
			if app != "" {
				child := domain.CallLogOrigin{Principal: origin.Principal, Mode: "agent", Agent: c.ChildAgent, SourceCall: c.ID}
				child.App = app
				pending = append(pending, child)
			}
		}
	}
	var external []string
	for id, c := range seen {
		if c.External && c.Execution == "external:"+id {
			external = append(external, id)
		}
	}
	if len(external) > 0 && s.ExternalCallTotals != nil {
		totals, err := s.ExternalCallTotals(ctx, origin.Tenant, external)
		if err != nil {
			return view, err
		}
		for _, id := range external {
			c := seen[id]
			c.Total, c.Reported = totals[id]
			seen[id] = c
		}
	}
	total := domain.SummarizeCalls(seen)
	view.Summary = &total
	return view, nil
}

func (s *Service) InspectCalls(ctx context.Context, o domain.CallLogOrigin, f domain.CallLogQuery) (domain.CallInspection, error) {
	result, err := s.Runs.InspectCalls(ctx, o, f)
	d := result.Detail
	if err != nil || d == nil || d.TargetKind != "external" || s.ExternalCallTotals == nil {
		return result, err
	}
	totals, err := s.ExternalCallTotals(ctx, o.Tenant, []string{d.ID})
	if err != nil {
		return result, err
	}
	if total, ok := totals[d.ID]; ok {
		d.Usage = domain.NewCallUsage(o.Tenant, "external", d.ID, total)
	}
	return result, nil
}

func (s *Service) PublicCallIcon(ctx context.Context, tenant string, icon *domain.CallTargetIcon) *domain.CallTargetIcon {
	if icon == nil || icon.Type != "image" || icon.URL != nil {
		return icon
	}
	if icon.Icon == nil {
		return nil
	}
	files := s.Knowledge.Files
	owned, err := files.Store.Upload(ctx, tenant, *icon.Icon)
	if err != nil {
		return nil
	}
	src, err := files.URL(owned.ID, "image", false)
	if err != nil {
		return nil
	}
	return &domain.CallTargetIcon{Type: "image", URL: &src}
}
