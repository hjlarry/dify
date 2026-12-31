package usecase

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type SpaceAdministration interface {
	SpaceAppBindings(context.Context, domain.SpaceSubject, *domain.SpaceAppBindingChange) ([]domain.SpaceAppBinding, error)
	LinkedAppCount(context.Context, domain.SpaceSubject, string) (int64, error)
	InitialSourceStore
	EnqueueMiss(context.Context, domain.MissJob) error
	ClaimMiss(context.Context) (*domain.MissJob, error)
	SettleMiss(context.Context, domain.MissJob, bool) error
	EnqueueSourceFinish(context.Context, domain.SourceFinish) error
	ClaimSourceFinish(context.Context) (*domain.SourceFinish, error)
	SettleSourceFinish(context.Context, domain.SourceFinish, bool) error
	ProductCredential(context.Context, string) (domain.Caller, error)
	ProductSpace(context.Context, domain.Caller, string) (string, error)
	CreateSpace(context.Context, domain.Scope, domain.SpaceCreation) (domain.SpaceCreated, error)
	DeleteSpace(context.Context, domain.SpaceSubject) error
	EditableSpace(context.Context, domain.SpaceSubject) (string, error)
	SetSpaceVisibility(context.Context, domain.SpaceSubject, string) error
	SetSpaceBackground(context.Context, domain.SpaceSubject, string) error
	AdvanceSpaceRevision(context.Context, domain.SpaceSubject, string, int64) error
	SpaceMembers(context.Context, domain.SpaceSubject, []domain.SpaceMember) ([]domain.SpaceMember, error)
	SpacePolicy(context.Context, domain.SpaceSubject, *domain.SpaceExternalChange) (domain.SpaceExternalAccess, error)
	SpaceTags(context.Context, domain.SpaceSubject, []string) ([]domain.SpaceTag, error)
}

// Enterprise answers for one account and control space. The repository
// intersects this result with the role observed in its own transaction.
func (s *Service) SpaceSubject(ctx context.Context, tenant, account, id string) (domain.SpaceSubject, error) {
	a := domain.SpaceSubject{Tenant: tenant, Account: account, Control: id}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return a, domain.ErrProductSpace
	}
	keys, err := s.Auth.Enterprise.KnowledgeSpacePermissions(ctx, tenant, account, []string{id})
	if err != nil || len(keys[id]) == 0 {
		return a, domain.ErrProductSpace
	}
	a.Permissions = keys[id]
	return a, nil
}

type InitialSourceStore interface {
	ClaimInitialSource(context.Context, int) (*domain.InitialSource, error)
	SettleInitialSource(context.Context, domain.InitialSource, domain.InitialOutcome) error
}
