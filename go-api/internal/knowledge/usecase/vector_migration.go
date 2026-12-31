package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type VectorMigrationStore interface {
	VectorMigrationPage(context.Context, string) ([]domain.Scope, error)
	VectorDestination(context.Context, domain.Scope) (domain.VectorMigration, error)
	WalkMigrationPoints(context.Context, domain.Index, func([]domain.Point) error) ([32]byte, error)
	CheckVectorMigration(context.Context, domain.VectorMigration, [32]byte, bool) error
}

type VectorMigrationResult struct {
	Scanned, Skipped, Migrated, Failed, Points int
}

type VectorMigrationEvent struct {
	Tenant, Dataset, Source, Target, Stage string
	Points                                 int
}

func (s *Service) MigrateVectors(ctx context.Context, store VectorMigrationStore, dry bool, report func(VectorMigrationEvent)) (out VectorMigrationResult, err error) {
	after := ""
	for {
		rows, err := store.VectorMigrationPage(ctx, after)
		if err != nil {
			return out, err
		}
		if len(rows) == 0 {
			break
		}
		for _, scope := range rows {
			after = scope.Dataset
			out.Scanned++
			e := VectorMigrationEvent{Tenant: scope.Tenant, Dataset: scope.Dataset, Stage: "read"}
			err := s.migrateVectors(ctx, store, scope, dry, &e)
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			switch {
			case err != nil:
				out.Failed++
				e.Stage = "failed_" + e.Stage
			case e.Stage == "skipped":
				out.Skipped++
			default:
				out.Points += e.Points
				if !dry {
					out.Migrated++
				}
			}
			if report != nil {
				report(e)
			}
		}
	}
	if out.Failed != 0 {
		return out, fmt.Errorf("vector migration failed for %d datasets", out.Failed)
	}
	return out, nil
}

func (s *Service) migrateVectors(ctx context.Context, store VectorMigrationStore, a domain.Scope, dry bool, e *VectorMigrationEvent) error {
	plan, err := store.VectorDestination(ctx, a)
	if err != nil {
		return err
	}
	k := plan.Target
	e.Source, e.Target = plan.Previous, k.Backend
	if plan.Previous == k.Backend {
		e.Stage = "skipped"
		return nil
	}
	if plan.Busy {
		e.Stage = "pending_jobs"
		return domain.ErrIndexChanged
	}
	index, ok := s.Vectors[k.Backend].(domain.MigrationIndex)
	if !ok || k.Backend == "tidb_on_qdrant" {
		e.Stage = "unsupported_target"
		return domain.ErrVectorRoute
	}
	a.Account = plan.Actor
	seen := map[string]bool{}
	var ids []string
	stamp, err := store.WalkMigrationPoints(ctx, k, func(batch []domain.Point) error {
		e.Stage = "source"
		for _, p := range batch {
			if p.Node == "" || p.Document == "" || p.Dataset != a.Dataset || p.Content == "" || seen[p.Node] {
				return errors.New("invalid or repeated segment in vector migration")
			}
			seen[p.Node] = true
			ids = append(ids, p.Node)
		}
		e.Points = len(ids)
		if dry {
			return nil
		}
		e.Stage = "embedding"
		embedded, err := s.embedPoints(ctx, a, domain.IndexWork{Index: k}, batch, nil)
		if err != nil {
			return err
		}
		if err = k.BindDimension(embedded); err != nil {
			return err
		}
		e.Stage = "upsert"
		if err = index.StageMigrationPoints(ctx, k, embedded); err != nil {
			return err
		}
		e.Stage = "source"
		return nil
	})
	if err != nil {
		return err
	}
	if dry {
		e.Stage = "proposed"
		return nil
	}
	// No transaction spans model or vector backend I/O. A failed migration
	// leaves the old route intact and can be replayed on the same point IDs.
	if k.Backend == "lindorm" && len(ids) == 0 {
		// Preserve the legacy factory's dimension probe only when there is
		// no actual document embedding from which to infer the layout.
		e.Stage = "embedding"
		model, e := s.model(ctx, a, "text-embedding", k.ModelProvider, k.Model)
		if e != nil {
			return e
		}
		vectors, e := s.embed(ctx, model, "query", []string{"hello word"}, nil)
		if e != nil {
			return e
		}
		if len(vectors) != 1 || len(vectors[0]) == 0 {
			return domain.ErrEmbedding
		}
		k.Lindorm.Dimension = len(vectors[0])
	}
	plan.Target = k
	e.Stage = "recheck"
	if err = store.CheckVectorMigration(ctx, plan, stamp, false); err != nil {
		return err
	}
	e.Stage = "verify"
	if err = index.VerifyAndPrune(ctx, k, ids); err != nil {
		return err
	}
	e.Stage = "cutover"
	if err = store.CheckVectorMigration(ctx, plan, stamp, true); err != nil {
		return err
	}
	e.Stage = "migrated"
	return nil
}
