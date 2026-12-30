package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SessionStatus(ctx context.Context, id string) (string, error) {
	if s.pool == nil {
		return "", domain.ErrUnavailable
	}
	state, err := sqlc.New(s.pool).AccountStatus(ctx, id)
	return state, notFound(err, domain.ErrSession)
}

func (s *Store) ActiveAccount(ctx context.Context, id string) error {
	state, err := s.SessionStatus(ctx, id)
	if err != nil {
		return err
	}
	if state != "active" {
		return domain.ErrSession
	}
	return nil
}

func (s *Store) PersonalCandidates(ctx context.Context, sub domain.ConsoleSubject, f domain.PersonalFilter) ([]domain.PersonalResource, error) {
	if f.Wanted == nil {
		f.Wanted = []string{}
	}
	rows, err := sqlc.New(s.pool).PersonalResourceCandidates(ctx, sqlc.PersonalResourceCandidatesParams{
		Account: sub.AccountID, Tenant: sub.ID, MemberRole: sub.Role, KindFilter: f.Kind, Keyword: f.Keyword, PageSize: int64(f.Limit), Wanted: f.Wanted,
		Rbac: f.RBAC, AllApps: f.Apps.All, AppIds: f.Apps.IDs, AllDatasets: f.Datasets.All, DatasetIds: f.Datasets.IDs, OwnDatasets: f.Datasets.IncludeOwn,
	})
	if err != nil {
		return nil, err
	}
	items := make([]domain.PersonalResource, 0, len(rows))
	for _, row := range rows {
		items = append(items, domain.PersonalResource{PersonalRef: domain.PersonalRef{Kind: row.Kind, ID: row.ID}, Name: row.Name, Tenant: sub.ID, Workspace: row.Workspace, Available: true, Deployments: []domain.PersonalResource{}})
	}
	return items, nil
}
