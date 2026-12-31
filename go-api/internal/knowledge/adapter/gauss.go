package adapter

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func pgEmbeddingType(backend string) string {
	if backend == "vastbase" {
		return "floatvector"
	}
	return "vector"
}

// These two PG-compatible drivers share the 1.21.1 embedding table layout.
// openGauss does not implement PostgreSQL ON CONFLICT. Replace only rows
// owned by this dataset, leaving the primary key to reject foreign IDs.
func (v *PGVector) writeGauss(ctx context.Context, tx pgx.Tx, k domain.Index, table string, points []domain.Point) error {
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	dim := len(points[0].Vector)
	typ := pgEmbeddingType(k.Backend)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", table); err != nil {
		return err
	}
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id UUID PRIMARY KEY,text TEXT NOT NULL,meta JSONB NOT NULL,embedding %s(%d) NOT NULL)`, table, typ, dim)
	if _, err = tx.Exec(ctx, ddl); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM "+table+" WHERE id=ANY($1::text[]::uuid[]) AND meta->>'dataset_id'=$2", ids, k.Dataset); err != nil {
		return err
	}
	stmt := "INSERT INTO " + table + " (id,text,meta,embedding) VALUES ($1::text::uuid,$2,$3,$4::text::" + typ + ")"
	var batch pgx.Batch
	for _, p := range points {
		vec, e := json.Marshal(p.Vector)
		if e != nil {
			return e
		}
		batch.Queue(stmt, p.Node, p.Content, p.VectorMetadata, string(vec))
	}
	if err = tx.SendBatch(ctx, &batch).Close(); err != nil {
		return err
	}
	// The legacy factories build graph indexes after populating the table.
	for _, stmt := range v.gaussIndexes(k, table, dim) {
		if _, err = tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (v *PGVector) gaussIndexes(k domain.Index, table string, dim int) []string {
	if k.Backend == "vastbase" {
		sum := md5.Sum([]byte("embedding_" + k.Collection))
		hash := fmt.Sprintf("%x", sum[:4])
		var ddl []string
		if dim <= 16384 {
			ddl = append(ddl, "CREATE INDEX IF NOT EXISTS embedding_cosine_idx_"+hash+" ON "+table+" USING graph_index (embedding floatvector_cosine_ops) WITH (m=16,ef_construction=64)")
		}
		return append(ddl, "CREATE INDEX IF NOT EXISTS embedding_fulltext_idx_"+hash+" ON "+table+" USING fulltext (text)")
	}
	if dim > 2000 {
		return nil
	}
	// k.Collection was validated by open. Preserve names generated from the
	// original unquoted table, including truncation by the server.
	name := "embedding_" + strings.ToLower(k.Collection)
	idx := "embedding_cosine_" + name + "_idx"
	params := "m=16,ef_construction=64"
	if v.EnablePQ {
		idx = "embedding_" + name + "_pq_idx"
		params += fmt.Sprintf(",enable_pq=on,pq_m=%d", dim/4)
	}
	return []string{"CREATE INDEX IF NOT EXISTS " + pgx.Identifier{idx}.Sanitize() + " ON " + table + " USING hnsw (embedding vector_cosine_ops) WITH (" + params + ")"}
}
