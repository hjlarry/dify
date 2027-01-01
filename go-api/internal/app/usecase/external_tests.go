package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) ExternalResult(ctx context.Context, sc domain.Scope, anchor string) (domain.View, error) {
	asset, _, err := s.ExternalDetail(ctx, sc)
	if err != nil {
		return nil, err
	}
	v, stats, err := s.Apps.ReadExternal(ctx, sc, anchor, "overview_test")
	if err != nil {
		return nil, err
	}
	if v.Generation == nil || asset["test_display_generation"] != float64(*v.Generation) {
		return nil, domain.ErrExternalConflict
	}
	if v.Outputs != nil {
		page, _ := v.Job["page_session_id"].(string)
		var sign func(any)
		sign = func(value any) {
			switch x := value.(type) {
			case map[string]any:
				if x["dify_model_identity"] == "__dify__file__" {
					file, _ := x["upload_file_id"].(string)
					link, _ := s.ExternalFileLink(ctx, sc, "output", v.ID, file, page, *v.Generation)
					x["url"], x["url_expires_at"] = link["url"], link["url_expires_at"]
					return
				}
				for _, item := range x {
					sign(item)
				}
			case []any:
				for _, item := range x {
					sign(item)
				}
			}
		}
		sign(v.Outputs)
	}
	return v.Result(anchor, stats), nil
}
