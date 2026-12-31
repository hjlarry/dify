package usecase

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var refreshCounter, _ = otel.Meter("dify.knowledge").Int64Counter("billing.vector_space_cache_refresh.count")

func (s *Service) refreshVectorUsage(ctx context.Context, j domain.Job) error {
	if s.Auth != nil && s.Auth.Config.Edition == "CLOUD" {
		_, err := s.Auth.SaaS.VectorSpace(ctx, j.Tenant, true)
		outcome := "success"
		if err != nil {
			outcome = "retry"
			if j.Attempt >= 4 {
				outcome = "exhausted"
			}
		}
		refreshCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
		if err != nil {
			return err
		}
	}
	return s.Store.Finish(ctx, j, nil)
}
