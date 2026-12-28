package usecase

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Templates interface {
	Templates(context.Context, string, string, domain.FilterPage) (domain.Page, error)
	TemplateSettings(context.Context, string, string) (domain.ExternalSettings, error)
	SaveTemplate(context.Context, domain.Scope, string, string, domain.ExternalSettings, string) (string, error)
	DeleteTemplate(context.Context, string, string) error
	ExternalTarget(context.Context, string, string) (domain.ExternalRequest, error)
	RecordQuery(context.Context, domain.Scope, string) error
}

func (s *Service) Template(ctx context.Context, a domain.Scope, id string) (domain.Object, error) {
	page, err := s.Store.Templates(ctx, a.Tenant, id, domain.FilterPage{Page: 1, Limit: 1})
	if err != nil {
		return nil, err
	}
	return page.Data[0], nil
}
func (s *Service) SaveTemplate(ctx context.Context, a domain.Scope, id, name string, settings domain.ExternalSettings) (domain.Object, error) {
	if name == "" || utf8.RuneCountInString(name) > 40 {
		return nil, domain.Invalid("Invalid template name.")
	}
	if _, err := settings.URL(); err != nil {
		return nil, err
	}
	if settings.Key == "" || strings.ContainsAny(settings.Key, "\r\n") {
		return nil, domain.Invalid("api_key is required")
	}
	expected := ""
	if id != "" {
		if uuid.Validate(id) != nil {
			return nil, domain.ErrTemplate
		}
		current, err := s.Store.TemplateSettings(ctx, a.Tenant, id)
		if err != nil {
			return nil, err
		}
		if settings.Key == domain.HiddenKey {
			settings, err = settings.Reuse(current)
			if err != nil {
				return nil, err
			}
			expected = current.Key
		}
	} else if settings.Key == domain.HiddenKey {
		return nil, domain.Invalid("api_key is required")
	}
	// The external probe must not hold a transaction or row lock. Check
	// the reused key again on write, so a rotation cannot be undone.
	if err := s.External.Check(ctx, settings); err != nil {
		return nil, err
	}
	id, err := s.Store.SaveTemplate(ctx, a, id, name, settings, expected)
	if err != nil {
		return nil, err
	}
	return s.Template(ctx, a, id)
}

func (s *Service) ExternalHit(ctx context.Context, a domain.Scope, query string, model, filters domain.Object) (domain.Object, error) {
	return s.externalHit(ctx, a, query, model, filters, true)
}
func (s *Service) externalHit(ctx context.Context, a domain.Scope, query string, model, filters domain.Object, record bool) (domain.Object, error) {
	if query == "" || utf8.RuneCountInString(query) > 250 {
		return nil, domain.Invalid("Invalid query.")
	}
	target, err := s.Store.ExternalTarget(ctx, a.Tenant, a.Dataset)
	if err != nil {
		return nil, domain.ErrHitTesting
	}
	if len(model) > 0 {
		target.Retrieval = model
	}
	target.Query, target.Filters = query, filters
	records, err := s.External.Retrieve(ctx, target)
	if err != nil {
		return nil, domain.ErrHitTesting
	}
	if record {
		if err = s.Store.RecordQuery(ctx, a, query); err != nil {
			return nil, err
		}
	}
	return domain.Object{"query": domain.Object{"content": query}, "records": records}, nil
}
