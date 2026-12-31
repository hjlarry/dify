package usecase

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"strings"
	"testing"
)

type bindingAccess = Access

type bindingStore struct {
	bindingAccess
	nonce, document string
	calls           int
	err             error
}

func (s *bindingStore) ClaimSpaceNonce(_ context.Context, id string) error {
	if s.nonce == id {
		return domain.ErrSpaceSignature
	}
	s.nonce = id
	return nil
}
func (s *bindingStore) TiDBBinding(_ context.Context, tenant string, create bool) (domain.TiDBBinding, error) {
	s.calls++
	if tenant != "workspace" || !create {
		return domain.TiDBBinding{}, domain.ErrVectorRoute
	}
	return domain.TiDBBinding{ClusterID: "cluster", Endpoint: "https://q", Account: "root", Password: "secret"}, nil
}
func (s *bindingStore) ReserveVectorSpace(_ context.Context, tenant, id string, b domain.VectorBudget) error {
	if tenant != "workspace" || b.Estimate != 12*(8*3072+3584) {
		return domain.ErrVectorReservation
	}
	s.document = id
	return s.err
}

type bindingBilling struct{ commercial.SaaSPort }

func (bindingBilling) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{Plan: "sandbox"}, nil
}
func (bindingBilling) VectorSpace(context.Context, string, bool) (commercial.Quota, error) {
	return commercial.Quota{Limit: 60}, nil
}
func TestSpaceBindingAdmission(t *testing.T) {
	store := &bindingStore{}
	svc := Service{Auth: &accounts.Console{SaaS: bindingBilling{}}, Store: store}
	svc.Auth.Config.Edition = "CLOUD"
	key := domain.NewSpaceBindingKey("tidb_on_qdrant", strings.Repeat("11", 32))
	req := domain.SpaceBindingRequest{Tenant: "workspace", Nonce: "one", Create: true, AdmissionOnly: true, Batch: strings.Repeat("a", 64), Count: 12, Dimension: 3072}
	ctx := t.Context()
	if v, err := svc.SealSpaceBinding(ctx, key, req); err != nil || v == "" || store.document != "knowledgefs:"+req.Batch || store.calls != 0 {
		t.Fatal(err)
	}
	req.AdmissionOnly = false
	if _, err := svc.SealSpaceBinding(ctx, key, req); err != domain.ErrSpaceSignature || store.calls != 0 {
		t.Fatal(err)
	}
	req.Nonce = "two"
	store.err = domain.VectorLimit{Estimated: 70, Limit: 60}
	if _, err := svc.SealSpaceBinding(ctx, key, req); !errors.Is(err, store.err) || store.calls != 0 {
		t.Fatal(err)
	}
	req.Nonce = "three"
	svc.Auth.Config.Edition = "ENTERPRISE"
	queried := ""
	svc.TiDBSQL = func(_ context.Context, id string) (string, int, error) {
		queried = id
		return "", 0, domain.ErrVectorRoute
	}
	if v, err := svc.SealSpaceBinding(ctx, key, req); err != nil || v == "" || queried != "cluster" || store.calls != 1 {
		t.Fatal(err, queried, store.calls)
	}
}
