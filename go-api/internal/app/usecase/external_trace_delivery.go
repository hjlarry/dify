package usecase

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Run one independent delivery. A failed provider never returns the business
// command to the worker queue. Only a conclusive transient rejection retries.
func (s *Service) DeliverExternalTrace(ctx context.Context) (bool, error) {
	d, err := s.Apps.ClaimExternalTrace(ctx, s.Auth.Config.EngineRouteKey == "")
	if err != nil || d == nil {
		return false, err
	}
	work, stop := context.WithTimeout(ctx, 90*time.Second)
	result := s.exportExternalTrace(work, d)
	stop()
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return true, s.Apps.FinishExternalTrace(finish, d, result)
}

func (s *Service) exportExternalTrace(ctx context.Context, d *domain.ExternalTraceDelivery) domain.TraceExportResult {
	keys := domain.TraceSecrets(d.Provider)
	if len(keys) == 0 || s.ExternalExporter == nil || s.Vault == nil {
		return domain.TraceExportResult{Code: "provider_unavailable"}
	}
	values, err := s.Vault.Decrypt(ctx, d.Tenant, d.Encrypted, keys)
	if err != nil {
		return domain.TraceExportResult{Code: "tracing_config_unreadable"}
	}
	dest, err := traceEndpoint(d.Provider, values)
	if err != nil {
		return domain.TraceExportResult{Code: "tracing_config_unreadable"}
	}
	if !d.Valid() {
		return domain.TraceExportResult{Code: "tracing_payload_invalid"}
	}
	if !s.Apps.ExternalTraceLive(ctx, d) {
		return domain.TraceExportResult{Outcome: domain.TraceRetryable}
	}
	return s.ExternalExporter.Export(ctx, d.Provider, dest, domain.TraceProjectURL(d.Provider, values), d.Tree)
}
