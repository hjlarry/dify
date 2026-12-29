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
	total := domain.SummarizeCalls(seen)
	view.Summary = &total
	return view, nil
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
