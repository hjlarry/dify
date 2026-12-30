package usecase

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"testing"
)

type stagePlan struct {
	commercial.SaaSPort
	plan string
}

func (p stagePlan) Subscription(_ context.Context, tenant string, excludeVector bool) (commercial.TenantEntitlements, error) {
	if tenant != "tenant" || !excludeVector || p.plan == "unavailable" {
		return commercial.TenantEntitlements{}, domain.ErrProductOperation
	}
	return commercial.TenantEntitlements{Plan: p.plan}, nil
}
func TestStagedFilePlan(t *testing.T) {
	s := Service{Auth: &accounts.Console{}, Files: Files{Limits: domain.UploadLimits{Knowledge: 5, PaidKnowledge: 15}}}
	for _, tt := range []struct {
		edition, plan string
		limit         int
	}{
		{"CLOUD", "sandbox", 5}, {"CLOUD", "team", 15}, {"CLOUD", "professional", 15}, {"ENTERPRISE", "unavailable", 5}, {"COMMUNITY", "unavailable", 5}, {"CLOUD", "unavailable", 0},
	} {
		s.Auth.Config.Edition = tt.edition
		s.Auth.SaaS = stagePlan{plan: tt.plan}
		var size int64
		_, err := s.StageDocument(t.Context(), domain.Scope{Tenant: "tenant"}, func(max int64) (domain.SpaceUpload, error) {
			size = max
			return domain.SpaceUpload{}, domain.ErrProductRejected
		})
		want := error(domain.ErrProductRejected)
		if tt.limit == 0 {
			want = domain.ErrProductOperation
		}
		if !errors.Is(err, want) || size != int64(tt.limit)<<20 {
			t.Fatal(tt, size, err)
		}
	}
	s.Files.Limits.Knowledge = 20
	s.Auth.SaaS = stagePlan{plan: "team"}
	if size, err := s.stageLimit(t.Context(), "tenant"); size != 20 || err != nil {
		t.Fatal(size, err)
	}
}
