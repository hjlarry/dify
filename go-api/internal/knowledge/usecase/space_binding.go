package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Admission-only requests accompany cached credentials and must never start
// provisioning or contact TiDB Cloud. Verification precedes the nonce claim.
func (s *Service) SealSpaceBinding(ctx context.Context, key *domain.SpaceBindingKey, req domain.SpaceBindingRequest) (string, error) {
	if err := s.Store.ClaimSpaceNonce(ctx, req.Nonce); err != nil {
		return "", err
	}
	if req.Batch != "" && s.Auth.Config.Edition == "CLOUD" {
		if err := s.reserveBatch(ctx, req.Tenant, "knowledgefs:"+req.Batch, req.Count, func() (int, error) { return req.Dimension, nil }); err != nil {
			return "", err
		}
	}
	if req.AdmissionOnly {
		return key.Seal(req, domain.TiDBBinding{}, "", 0)
	}
	binding, err := s.Store.TiDBBinding(ctx, req.Tenant, req.Create)
	if err != nil {
		return "", err
	}
	var host string
	var port int
	if s.TiDBSQL != nil && binding.ClusterID != "" {
		// Missing SQL metadata must not invalidate otherwise usable vector access.
		if h, p, err := s.TiDBSQL(ctx, binding.ClusterID); err == nil {
			host, port = h, p
		}
	}
	return key.Seal(req, binding, host, port)
}
