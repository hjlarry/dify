package usecase

import (
	"context"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) CheckKnowledgeRate(ctx context.Context, tenant string) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	limit, err := s.Auth.SaaS.KnowledgeRateLimit(ctx, tenant)
	if err != nil || limit < 0 {
		return err
	}
	count, err := s.Store.KnowledgeRequests(ctx, tenant)
	if err != nil {
		return err
	}
	if count > limit {
		return domain.ErrRetrievalRate
	}
	return nil
}

// CheckDocumentUpload guards Console knowledge uploads before the file is saved.
// Document creation checks the batch size and reserves capacity separately.
func (s *Service) CheckDocumentUpload(ctx context.Context, tenant string) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	ent, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return err
	}
	if q := ent.Quotas["documents_upload_quota"]; q.Limit > 0 && q.Size >= float64(q.Limit) {
		return identity.Reject(403, "forbidden", "The number of documents has reached the limit of your subscription.")
	}
	return nil
}

// CheckConsoleStorage matches Console write admission. An unknown estimate is
// handled by the ingestion reservation, while the Service API has its own
// rate and fallback rules.
func (s *Service) CheckConsoleStorage(ctx context.Context, tenant string, addSegment bool) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	q, err := s.Auth.SaaS.VectorSpace(ctx, tenant, false)
	if err != nil {
		return err
	}
	if q.Limit > 0 && q.Size >= float64(q.Limit) {
		return identity.Reject(403, "forbidden", "The capacity of the knowledge storage space has reached the limit of your subscription.")
	}
	if addSegment {
		return s.checkKnowledgePlan(ctx, tenant, false)
	}
	return nil
}

func (s *Service) CheckKnowledgeWrite(ctx context.Context, tenant string, vector, paid bool) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	unknown := false
	if vector {
		q, err := s.Auth.SaaS.VectorSpace(ctx, tenant, false)
		if err != nil {
			return err
		}
		unknown = q.UsageUnknown
		if q.Limit > 0 && q.Size >= float64(q.Limit) {
			return identity.Reject(403, "forbidden", "The capacity of the vector space has reached the limit of your subscription.")
		}
	}
	if paid || unknown {
		if err := s.checkKnowledgePlan(ctx, tenant, unknown); err != nil {
			return err
		}
	}
	return s.CheckKnowledgeRate(ctx, tenant)
}

func (s *Service) checkKnowledgePlan(ctx context.Context, tenant string, unknown bool) error {
	sub, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
	if err != nil || sub.Plan != "sandbox" {
		return err
	}
	if unknown {
		return identity.Reject(503, "service_unavailable", "Unable to verify vector space usage right now. Please try again later.")
	}
	return identity.Reject(403, "forbidden", "To unlock this feature and elevate your Dify experience, please upgrade to a paid plan.")
}

// A stored app supplies the binding for an end user. For console runs also
// check current workspace membership and dataset access at execution time.
func (s *Service) retrievalIndexes(ctx context.Context, c domain.Caller, ids []string, query bool) ([]domain.Index, error) {
	role, err := s.Store.RetrievalRole(ctx, c)
	if err != nil {
		return nil, err
	}
	if query {
		if err = s.CheckKnowledgeRate(ctx, c.Tenant); err != nil {
			return nil, err
		}
	}
	ids, err = domain.UniqueIDs(ids)
	if err != nil {
		return nil, err
	}
	ids, err = s.Store.Available(ctx, c.Tenant, ids)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Index, 0, len(ids))
	for _, id := range ids {
		if err = s.checkRetrievalAccess(ctx, c, role, id); err != nil {
			return nil, err
		}
		k, err := s.Store.Index(ctx, c.Tenant, id)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

func (s *Service) checkRetrievalAccess(ctx context.Context, c domain.Caller, role, id string) error {
	if c.Role == "account" {
		a := domain.Scope{Tenant: c.Tenant, Dataset: id, Account: c.User, Role: role, RBAC: s.Auth.Config.RBACEnabled}
		if a.RBAC {
			ok, err := s.Auth.Enterprise.CheckAccess(ctx, a.Tenant, c.User, "dataset_use", "dataset", id)
			if err != nil {
				return err
			}
			if !ok {
				return domain.ErrForbidden
			}
		} else if !legacyRole(role, "dataset_use", false) {
			return domain.ErrForbidden
		}
		if err := s.Store.Access(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

// RetrievalTools only describes accessible, configured datasets. A later
// Retrieve checks current permissions again and counts the actual query.
func (s *Service) RetrievalTools(ctx context.Context, c domain.Caller, ids []string) ([]domain.Index, error) {
	return s.retrievalIndexes(ctx, c, ids, false)
}
