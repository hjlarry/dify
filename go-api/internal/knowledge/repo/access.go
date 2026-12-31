package repo

import (
	"context"
	"errors"
	"github.com/redis/go-redis/v9"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Store struct {
	Clusters        domain.TiDBClusters
	TiDBFallback    string
	Objects         blob.Store
	KeywordStorage  string
	Cache           *redis.Client
	Prefix          string
	Pool            *pgxpool.Pool
	VectorPrefix    string
	VectorStore     string
	Lindorm         domain.LindormLayout
	VectorWhitelist bool
}

func missing(err, kind error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return kind
	}
	return err
}

func (s *Store) Authenticate(ctx context.Context, token, dataset string) (domain.Scope, error) {
	a := domain.Scope{Dataset: dataset, Role: "owner"}
	if token == "" {
		return a, identity.ErrNoBearer
	}
	if s.Pool == nil {
		return a, identity.ErrUnavailable
	}
	q := sqlc.New(s.Pool)
	if strings.HasPrefix(token, "sk-") {
		k, err := q.GetResourceKey(ctx, token)
		if err != nil {
			return a, missing(err, identity.ErrInvalidResourceKey)
		}
		a.Resource, a.Tenant, a.Credential = true, k.TenantID, k.CredentialID
		a.Grants, err = q.ResourceDatasetGrants(ctx, sqlc.ResourceDatasetGrantsParams{Tenant: a.Tenant, Credential: a.Credential})
		if err != nil {
			return a, err
		}
		if dataset != "" && !slices.Contains(a.Grants, dataset) {
			return a, domain.ErrResourceScope
		}
	} else {
		k, err := q.GetDatasetKey(ctx, token)
		if err != nil {
			return a, missing(err, identity.ErrInvalidKey)
		}
		if k.Restricted && (dataset == "" || !slices.Contains(k.Grants, dataset)) {
			return a, domain.ErrScope
		}
		a.Tenant, a.Credential = k.Tenant, k.Credential
	}
	var err error
	a.Account, err = q.KnowledgeOwner(ctx, a.Tenant)
	if err != nil {
		return a, missing(err, identity.Reject(401, "unauthorized", "Tenant does not exist."))
	}
	if err = access(ctx, q, a); err != nil {
		return a, err
	}
	if a.Resource {
		err = q.TouchResourceKey(ctx, sqlc.TouchResourceKeyParams{Tenant: a.Tenant, Credential: a.Credential})
	} else {
		err = q.TouchDatasetKey(ctx, sqlc.TouchDatasetKeyParams{Tenant: a.Tenant, Credential: a.Credential})
	}
	return a, err
}

func access(ctx context.Context, q *sqlc.Queries, a domain.Scope) error {
	if a.Dataset == "" {
		return nil
	}
	d, err := q.DatasetAccess(ctx, sqlc.DatasetAccessParams{Tenant: a.Tenant, Dataset: a.Dataset, Account: a.Account})
	if err != nil {
		return missing(err, domain.ErrMissing)
	}
	return a.Check(d.Permission, d.Maintainer, d.Granted, d.EnableApi)
}

func (s *Store) Access(ctx context.Context, a domain.Scope) error {
	if s.Pool == nil {
		return identity.ErrUnavailable
	}
	return access(ctx, sqlc.New(s.Pool), a)
}

// Recheck access after taking the dataset lock. Key creation and dataset
// deletion also lock the tenant first so grants cannot broaden on cascade.
func (s *Store) change(ctx context.Context, a domain.Scope, workspace bool, fn func(*sqlc.Queries) error) error {
	if s.Pool == nil {
		return identity.ErrUnavailable
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if workspace {
			if _, err := q.LockKnowledgeWorkspace(ctx, a.Tenant); err != nil {
				return missing(err, domain.ErrForbidden)
			}
		}
		if a.Dataset != "" {
			if _, err := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: a.Tenant, Dataset: a.Dataset}); err != nil {
				return missing(err, domain.ErrMissing)
			}
			if err := access(ctx, q, a); err != nil {
				return err
			}
		}
		if a.Service() {
			if err := checkCredential(ctx, q, a); err != nil {
				return err
			}
		}
		return fn(q)
	})
}
func checkCredential(ctx context.Context, q *sqlc.Queries, a domain.Scope) error {
	ok, err := q.CheckDatasetCredential(ctx, sqlc.CheckDatasetCredentialParams{Tenant: a.Tenant, Dataset: a.Dataset, Credential: a.Credential, Resource: a.Resource})
	if err != nil {
		return err
	}
	if !ok {
		if a.Resource {
			return domain.ErrResourceScope
		}
		return domain.ErrScope
	}
	return nil
}
