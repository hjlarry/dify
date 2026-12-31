package repo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) QdrantIndexCollections(ctx context.Context) ([]string, error) {
	return sqlc.New(s.Pool).QdrantIndexCollections(ctx)
}

func (s *Store) VectorMigrationPage(ctx context.Context, after string) ([]domain.Scope, error) {
	rows, err := sqlc.New(s.Pool).VectorMigrationPage(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Scope, len(rows))
	for i, r := range rows {
		out[i] = domain.Scope{Tenant: r.Tenant, Dataset: r.Dataset}
	}
	return out, nil
}

func (s *Store) VectorDestination(ctx context.Context, scope domain.Scope) (domain.VectorMigration, error) {
	return s.vectorDestination(ctx, sqlc.New(s.Pool), scope)
}

func (s *Store) vectorDestination(ctx context.Context, q *sqlc.Queries, scope domain.Scope) (domain.VectorMigration, error) {
	r, err := q.VectorMigrationSettings(ctx, sqlc.VectorMigrationSettingsParams{Tenant: scope.Tenant, Dataset: scope.Dataset})
	if err != nil {
		return domain.VectorMigration{}, missing(err, domain.ErrIndexChanged)
	}
	k := domain.Index{Tenant: scope.Tenant, Dataset: scope.Dataset, Technique: "high_quality", ModelProvider: r.EmbeddingProvider, Model: r.EmbeddingModel, KeywordNumber: int(value(r.KeywordNumber)), Multimodal: r.IsMultimodal, Backend: s.VectorStore, Collection: s.datasetCollection(s.VectorStore, scope.Dataset)}
	if k.Backend == "lindorm" {
		k.Lindorm = s.Lindorm
	}
	o := domain.VectorMigration{Target: k, Actor: r.Creator, Revision: r.Revision, Busy: r.Busy}
	var route object
	if r.Route != "" && json.Unmarshal([]byte(r.Route), &route) != nil {
		return o, domain.ErrVectorRoute
	}
	if len(route) > 0 {
		o.Previous = domain.Text(route["type"])
		if o.Previous == "" {
			return o, domain.ErrVectorRoute
		}
	}
	if k.Backend == "qdrant" && r.HasBinding {
		if r.Collection == "" {
			return o, domain.ErrVectorRoute
		}
		o.Target.Collection = r.Collection
	}
	return o, nil
}

func (s *Store) WalkMigrationPoints(ctx context.Context, k domain.Index, visit func([]domain.Point) error) ([32]byte, error) {
	return walkMigrationPoints(ctx, sqlc.New(s.Pool), k, visit)
}

// Hash the ordered source pages, including their IDs, before the caller
// embeds them. Recheck the same inputs under the dataset lock at cutover.
func walkMigrationPoints(ctx context.Context, q *sqlc.Queries, k domain.Index, visit func([]domain.Point) error) (stamp [32]byte, err error) {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, children := range []bool{false, true} {
		p := sqlc.VectorMigrationPointsParams{Tenant: k.Tenant, Dataset: k.Dataset, Children: children}
		for {
			rows, err := q.VectorMigrationPoints(ctx, p)
			if err != nil {
				return stamp, err
			}
			if len(rows) == 0 {
				break
			}
			if err := encoder.Encode(rows); err != nil {
				return stamp, err
			}
			if visit != nil {
				batch := make([]domain.Point, len(rows))
				for i, r := range rows {
					batch[i] = domain.Point{VectorMetadata: domain.VectorMetadata{Node: r.Node, Hash: r.Hash, Document: r.Document, Dataset: k.Dataset}, Content: r.Content}
				}
				if err := visit(batch); err != nil {
					return stamp, err
				}
			}
			p.AfterID = rows[len(rows)-1].RowID
		}
	}
	copy(stamp[:], h.Sum(nil))
	return stamp, nil
}

func (s *Store) CheckVectorMigration(ctx context.Context, plan domain.VectorMigration, stamp [32]byte, commit bool) error {
	k := plan.Target
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: k.Tenant, Dataset: k.Dataset}); err != nil {
			return missing(err, domain.ErrIndexChanged)
		}
		latest, err := s.vectorDestination(ctx, q, domain.Scope{Tenant: k.Tenant, Dataset: k.Dataset})
		if err != nil {
			return err
		}
		if latest.Busy || latest.Revision != plan.Revision || !latest.Target.CanPin(k) {
			return domain.ErrIndexChanged
		}
		actual, err := walkMigrationPoints(ctx, q, k, nil)
		if err != nil {
			return err
		}
		if actual != stamp {
			return domain.ErrIndexChanged
		}
		if !commit {
			return nil
		}
		route, err := vectorRoute(k)
		if err != nil {
			return err
		}
		n, err := q.PublishMigratedVectorRoute(ctx, sqlc.PublishMigratedVectorRouteParams{Tenant: k.Tenant, Dataset: k.Dataset, Revision: plan.Revision, Route: string(route)})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrIndexChanged
		}
		return nil
	})
}
