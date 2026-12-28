package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Segments interface {
	SegmentParent(context.Context, domain.SegmentRef) (domain.SegmentParent, error)
	Segments(context.Context, domain.SegmentRef, domain.SegmentFilter, bool) (domain.SegmentPage, error)
}

func (s *Service) ListSegments(ctx context.Context, r domain.SegmentRef, f domain.SegmentFilter, children bool) (domain.Object, error) {
	p, err := s.Store.Segments(ctx, r, f, children)
	if err != nil {
		return nil, err
	}
	if !children {
		if err = s.Files.SignContent(ctx, r.Tenant, p.Data); err != nil {
			return nil, err
		}
	}
	if children || !r.Service() {
		return p.Console(), nil
	}
	if r.Segment != "" {
		return domain.Object{"data": p.Data[0], "doc_form": p.Form}, nil
	}
	return domain.Object{"data": p.Data, "doc_form": p.Form, "total": p.Total, "has_more": p.More, "page": p.Page.Page, "limit": p.Limit}, nil
}
