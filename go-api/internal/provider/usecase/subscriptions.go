package usecase

import (
	"context"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) TriggerURL(endpoint string) string {
	return strings.TrimRight(s.Auth.Config.TriggerURL, "/") + "/triggers/plugin/" + url.PathEscape(endpoint)
}

func (s *Service) ListTriggerSubscriptions(ctx context.Context, sc domain.Scope, id domain.ID) ([]Object, error) {
	rows, err := s.Store.TriggerSubscriptions(ctx, sc, id, "")
	if err != nil {
		return nil, err
	}
	out := make([]Object, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, id)
	if err != nil {
		return nil, err
	}
	masked := func(kind, raw string) (domain.Credentials, error) {
		clear, err := s.openTriggerFields(ctx, sc.Tenant, p, kind, raw)
		if err != nil {
			return nil, err
		}
		fields, err := p.Fields(kind)
		if err != nil {
			return nil, err
		}
		return clear.MaskTool(domain.Secrets(fields)), nil
	}
	for _, row := range rows {
		creds, err := masked(row.Kind, row.Credentials)
		if err != nil {
			return nil, err
		}
		props, err := masked("properties", row.Properties)
		if err != nil {
			return nil, err
		}
		out = append(out, Object{"id": row.ID, "name": row.Name, "provider": row.Provider, "credential_type": row.Kind,
			"credentials": creds, "endpoint": s.TriggerURL(row.Endpoint), "properties": props, "parameters": row.Parameters, "workflows_in_use": row.Workflows})
	}
	return out, nil
}
