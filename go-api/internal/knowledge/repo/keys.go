package repo

import (
	"context"
	"crypto/rand"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Keys(ctx context.Context, a domain.Scope) ([]domain.Key, error) {
	if a.Service() {
		return nil, domain.ErrForbidden
	}
	if err := s.Access(ctx, a); err != nil {
		return nil, err
	}
	rows, err := sqlc.New(s.Pool).DatasetKeys(ctx, a.Tenant)
	if err != nil {
		return nil, err
	}
	items := make([]domain.Key, 0, len(rows))
	for _, r := range rows {
		key := domain.Key{KeyBindings: domain.KeyBindings{Datasets: r.Datasets, Spaces: r.Spaces}, ID: r.KID, Token: "***", Type: "dataset", Created: r.CreatedAt.Time.Unix()}
		if !key.Only(a.Dataset) {
			continue
		}
		if len(r.Token) > 8 {
			key.Token = r.Token[:5] + "..." + r.Token[len(r.Token)-4:]
		}
		if r.LastUsedAt.Valid {
			v := r.LastUsedAt.Time.Unix()
			key.Used = &v
		}
		items = append(items, key)
	}
	return items, nil
}

func (s *Store) CreateKey(ctx context.Context, a domain.Scope, b domain.KeyBindings) (domain.Key, error) {
	var key domain.Key
	if a.Service() {
		return key, domain.ErrForbidden
	}
	prefix := "dataset-"
	if a.Dataset != "" {
		prefix = "ds-"
		b = domain.KeyBindings{Datasets: []string{a.Dataset}}
	}
	var err error
	if b.Datasets, err = domain.UniqueIDs(b.Datasets); err != nil {
		return key, err
	}
	if b.Spaces, err = domain.UniqueIDs(b.Spaces); err != nil {
		return key, err
	}
	err = s.change(ctx, a, true, func(q *sqlc.Queries) error {
		keys, err := q.DatasetKeys(ctx, a.Tenant)
		if err != nil {
			return err
		}
		if len(keys) >= 10 {
			return domain.ErrKeyLimit
		}
		token := prefix + rand.Text()[:24]
		row, err := q.AddDatasetKey(ctx, sqlc.AddDatasetKeyParams{Tenant: a.Tenant, Secret: token})
		if err != nil {
			return err
		}
		for _, id := range b.Datasets {
			if _, err = q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: a.Tenant, Dataset: id}); err != nil {
				return missing(err, identity.Reject(400, "bad_request", "Unknown knowledge base id(s): "+id))
			}
			if err = q.BindDatasetKey(ctx, sqlc.BindDatasetKeyParams{Tenant: a.Tenant, Credential: row.ID, Binding: uuid.NewString(), Kind: "dataset", Dataset: id}); err != nil {
				return err
			}
		}
		for _, id := range b.Spaces {
			if _, err = q.LockKnowledgeSpace(ctx, sqlc.LockKnowledgeSpaceParams{Tenant: a.Tenant, Space: id}); err != nil {
				return missing(err, identity.Reject(400, "bad_request", "Unknown knowledge space id(s): "+id))
			}
			if err = q.BindDatasetKey(ctx, sqlc.BindDatasetKeyParams{Tenant: a.Tenant, Credential: row.ID, Binding: uuid.NewString(), Kind: "knowledge_fs_space", Space: id}); err != nil {
				return err
			}
		}
		key = domain.Key{KeyBindings: b, ID: row.ID, Token: token, Type: "dataset", Created: row.CreatedAt.Time.Unix()}
		return nil
	})
	return key, err
}

func (s *Store) DeleteKey(ctx context.Context, a domain.Scope, id string) error {
	if a.Service() {
		return domain.ErrForbidden
	}
	if uuid.Validate(id) != nil {
		return domain.ErrKeyMissing
	}
	return s.change(ctx, a, true, func(q *sqlc.Queries) error {
		n, err := q.RevokeDatasetKey(ctx, sqlc.RevokeDatasetKeyParams{Tenant: a.Tenant, Dataset: a.Dataset, Credential: id})
		if err == nil && n == 0 {
			return domain.ErrKeyMissing
		}
		return err
	})
}

func (s *Store) EnableAPI(ctx context.Context, a domain.Scope, enabled bool) error {
	if a.Service() || a.Dataset == "" {
		return domain.ErrForbidden
	}
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		return q.SetDatasetAPI(ctx, sqlc.SetDatasetAPIParams{Tenant: a.Tenant, Account: a.Account, Dataset: a.Dataset, Enabled: enabled})
	})
}
