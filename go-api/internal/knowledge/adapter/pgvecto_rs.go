package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// PGVectoRS and Relyt use the vectors extension. Both release drivers
// generate physical row IDs independently of the Dify node ID.
type PGVectoRS struct {
	VectorDatabase
	Relyt bool
}
type rsTable struct {
	db                                                        *pgxpool.Pool
	name, index, idType, text, meta, jsonType, vector, metric string
}

func (v *PGVectoRS) open(ctx context.Context, k domain.Index) (rsTable, error) {
	var bad rsTable
	if k.Tenant == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) || len(k.Collection) > 63 {
		return bad, domain.ErrVectorRoute
	}
	name := strings.ToLower(k.Collection)
	r := rsTable{idType: "uuid", text: "text", meta: "meta", jsonType: "jsonb", vector: "vector", metric: "<=>"}
	if v.Relyt {
		if k.Backend != "relyt" {
			return bad, domain.ErrVectorRoute
		}
		// Relyt quotes the original collection name, including its case.
		name = k.Collection
		r = rsTable{idType: "text", text: "document", meta: "metadata", jsonType: "json", vector: "embedding", metric: "<->"}
	} else if k.Backend != "pgvecto-rs" {
		return bad, domain.ErrVectorRoute
	}
	r.name = pgx.Identifier{name}.Sanitize()
	r.index = pgx.Identifier{strings.ToLower(name) + "_embedding_index"}.Sanitize()
	var err error
	r.db, err = v.connect(ctx)
	return r, err
}

func (r rsTable) ensure(ctx context.Context, tx pgx.Tx, dim int) error {
	ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, %s text NOT NULL, %s %s NOT NULL, %s vector(%d) NOT NULL) USING heap", r.name, r.idType, r.text, r.meta, r.jsonType, r.vector, dim)
	if _, err := tx.Exec(ctx, ddl); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "CREATE INDEX IF NOT EXISTS "+r.index+" ON "+r.name+" USING vectors("+r.vector+` vector_l2_ops)
 WITH (options = $$
 optimizing.optimizing_threads = 30
 segment.max_growing_segment_size = 2000
 segment.max_sealed_segment_size = 30000000
 [indexing.hnsw]
 m=30
 ef_construction=500
 $$)`)
	return err
}

func (r rsTable) owner() string { return r.meta + "->>'dataset_id'=$1" }
func (r rsTable) nodes() string { return r.meta + "->>'doc_id'=ANY($2::text[])" }
func (r rsTable) lock(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", r.name)
	return err
}

func (v *PGVectoRS) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	r, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lock(ctx, tx); err != nil {
			return err
		}
		if !v.Relyt {
			if err := ensureVectorExtension(ctx, tx, "vectors"); err != nil {
				return err
			}
		}
		if err := r.ensure(ctx, tx, len(points[0].Vector)); err != nil {
			return err
		}
		// Keep the original row ID, removing duplicate aliases only inside
		// the same transaction as the replacement.
		old := map[string]string{}
		rows, err := tx.Query(ctx, "DELETE FROM "+r.name+" WHERE "+r.owner()+" AND "+r.nodes()+" RETURNING id::text,"+r.meta+"->>'doc_id'", k.Dataset, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, node string
			if err = rows.Scan(&id, &node); err != nil {
				rows.Close()
				return err
			}
			old[node] = id
		}
		if err = rows.Err(); err != nil {
			return err
		}
		stmt := "INSERT INTO " + r.name + " (id," + r.text + "," + r.meta + "," + r.vector + ") VALUES ($1::text::" + r.idType + ",$2,$3,$4::text::vector)"
		var batch pgx.Batch
		for _, p := range points {
			id := old[p.Node]
			if id == "" {
				id = uuid.NewString()
			}
			vec, e := json.Marshal(p.Vector)
			if e != nil {
				return e
			}
			meta := struct {
				domain.VectorMetadata
				Group string `json:"group_id,omitempty"`
			}{VectorMetadata: p.VectorMetadata}
			if v.Relyt {
				meta.Group = k.Dataset
			}
			batch.Queue(stmt, id, p.Content, meta, string(vec))
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
	return vectorDBError(ctx, err)
}

func (v *PGVectoRS) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	r, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, "DELETE FROM "+r.name+" WHERE "+r.owner()+" AND "+r.nodes(), k.Dataset, ids)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v *PGVectoRS) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if len(q.Vector) == 0 || q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 {
		return nil, nil
	}
	r, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	vector, err := json.Marshal(q.Vector)
	if err != nil {
		return nil, domain.ErrVectorStore
	}
	distance := r.vector + " " + r.metric + " $2::text::vector"
	stmt := "SELECT " + r.meta + "," + r.text + ",1-(" + distance + ") FROM " + r.name + " WHERE " + r.owner() + " AND ($3::text[] IS NULL OR " + r.meta + "->>'document_id'=ANY($3::text[])) ORDER BY " + distance + " LIMIT $4"
	var out []domain.Point
	err = pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if v.Relyt {
			if _, e := tx.Exec(ctx, "SET LOCAL vectors.enable_search_growing=on; SET LOCAL vectors.enable_search_write=on"); e != nil {
				return e
			}
		}
		rows, e := tx.Query(ctx, stmt, k.Dataset, string(vector), q.Documents, q.Limit)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.Point
			if e = rows.Scan(&p.VectorMetadata, &p.Content, &p.Score); e != nil {
				return e
			}
			if p.Score >= q.Threshold {
				out = append(out, p)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	return out, nil
}

func (v *PGVectoRS) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *PGVectoRS) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	r, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if nodes == nil {
		nodes = []string{}
	}
	err = pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lock(ctx, tx); err != nil {
			return err
		}
		var count, distinct int
		if err := tx.QueryRow(ctx, "SELECT count(*),count(DISTINCT "+r.meta+"->>'doc_id') FROM "+r.name+" WHERE "+r.owner()+" AND "+r.nodes(), k.Dataset, nodes).Scan(&count, &distinct); err != nil {
			return err
		}
		if count != len(nodes) || distinct != len(nodes) {
			return domain.ErrVectorStore
		}
		_, err := tx.Exec(ctx, "DELETE FROM "+r.name+" WHERE "+r.owner()+" AND NOT coalesce("+r.nodes()+",false)", k.Dataset, nodes)
		return err
	})
	var pgErr *pgconn.PgError
	if len(nodes) == 0 && errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		return nil
	}
	return vectorDBError(ctx, err)
}
