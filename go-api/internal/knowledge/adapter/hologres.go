package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Hologres uses PostgreSQL's wire protocol but stores float4 arrays and
// configures HGraph with table properties instead of pgvector extensions.
type Hologres struct {
	VectorDatabase
	Tokenizer, Distance, Quantization string
	MaxDegree, EFConstruction         int
}

func (v *Hologres) distanceFunction() string {
	switch v.Distance {
	case "Cosine":
		return "approx_cosine_distance"
	case "Euclidean":
		return "approx_euclidean_distance"
	case "InnerProduct":
		return "approx_inner_product_distance"
	}
	return ""
}

func (v *Hologres) open(ctx context.Context, k domain.Index) (*pgxpool.Pool, string, error) {
	if k.Backend != "hologres" || k.Dataset == "" || k.Tenant == "" || !collectionName.MatchString(k.Collection) || v.Schema == "" || v.distanceFunction() == "" || v.MaxDegree < 1 || v.EFConstruction < 1 {
		return nil, "", domain.ErrVectorRoute
	}
	switch v.Tokenizer {
	case "jieba", "ik", "icu", "whitespace", "standard", "keyword", "simple", "ngram", "pinyin":
	default:
		return nil, "", domain.ErrVectorRoute
	}
	switch v.Quantization {
	case "sq8", "sq8_uniform", "fp16", "fp32", "rabitq":
	default:
		return nil, "", domain.ErrVectorRoute
	}
	db, err := v.connect(ctx)
	return db, pgx.Identifier{"embedding_" + strings.ToLower(k.Collection)}.Sanitize(), err
}

func (v *Hologres) ddl(k domain.Index, table string, dim int) []string {
	// All SQL literals below are closed sets or validated names. The builder
	// defaults come from holo-search-sdk 0.4.2.
	params := fmt.Sprintf(`{"embedding":{"algorithm":"HGraph","distance_method":"%s","builder_params":{"max_degree":%d,"ef_construction":%d,"base_quantization_type":"%s","use_reorder":%t,"precise_quantization_type":"fp32","precise_io_type":"block_memory_io","max_total_size_to_merge_mb":4096,"build_thread_count":16}}}`, v.Distance, v.MaxDegree, v.EFConstruction, v.Quantization, v.Quantization == "rabitq")
	return []string{
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (id TEXT PRIMARY KEY,text TEXT NOT NULL,meta JSONB NOT NULL,embedding float4[] NOT NULL CHECK(array_ndims(embedding)=1 AND array_length(embedding,1)=%d))", table, dim),
		fmt.Sprintf("CALL set_table_property('embedding_%s','vectors','%s')", strings.ToLower(k.Collection), params),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s USING FULLTEXT (text) WITH (tokenizer = '%s')", pgx.Identifier{"ft_idx_" + k.Collection}.Sanitize(), table, v.Tokenizer),
	}
}

func (v *Hologres) ensure(ctx context.Context, db *pgxpool.Pool, k domain.Index, table string, dim int) error {
	var exists bool
	err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname=$1 AND tablename=$2::text::name)", v.Schema, "embedding_"+strings.ToLower(k.Collection)).Scan(&exists)
	if err != nil || exists {
		return err
	}
	// A partial setup must not leave a table that the next retry treats as
	// ready. Hologres prohibits mixing DDL with DML in a transaction.
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, s := range v.ddl(k, table, dim) {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
}

func (v *Hologres) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	if _, err := vectorPointIDs(k.Dataset, points); err != nil {
		return err
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if err = v.ensure(ctx, db, k, table, len(points[0].Vector)); err != nil {
		return vectorDBError(ctx, err)
	}
	for batch := range slices.Chunk(points, 100) {
		values := make([]string, len(batch))
		args := make([]any, 0, len(batch)*4)
		for i, p := range batch {
			vector, e := holoVector(p.Vector)
			if e != nil {
				return e
			}
			pos := len(args)
			values[i] = fmt.Sprintf("($%d,$%d,$%d,$%d::text::float4[])", pos+1, pos+2, pos+3, pos+4)
			args = append(args, p.Node, p.Content, p.VectorMetadata, vector)
		}
		stmt := "INSERT INTO " + table + " (id,text,meta,embedding) VALUES " + strings.Join(values, ",") +
			" ON CONFLICT(id) DO UPDATE SET text=excluded.text,meta=excluded.meta,embedding=excluded.embedding WHERE " + table + ".meta->>'dataset_id'=excluded.meta->>'dataset_id'"
		tag, err := db.Exec(ctx, stmt, args...)
		if err != nil {
			return vectorDBError(ctx, err)
		}
		if tag.RowsAffected() != int64(len(batch)) {
			return domain.ErrVectorStore
		}
	}
	return nil
}

func holoVector(vec []float64) (string, error) {
	raw, err := json.Marshal(vec)
	if err != nil || len(vec) == 0 {
		return "", domain.ErrEmbedding
	}
	raw[0], raw[len(raw)-1] = '{', '}'
	return string(raw), nil
}

func (v *Hologres) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func holoMissing(err error) bool {
	var sqlErr *pgconn.PgError
	return errors.As(err, &sqlErr) && sqlErr.Code == "42P01"
}

func (v *Hologres) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "DELETE FROM "+table+" WHERE meta->>'dataset_id'=$1 AND id=ANY($2::text[])", k.Dataset, ids)
	if holoMissing(err) {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v *Hologres) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []string{}
	}
	// Hologres normally commits each DML statement independently. Guard the
	// deletion itself with the full expected count, then verify the survivors.
	exact := "SELECT count(*) FROM " + table + " WHERE meta->>'dataset_id'=$1 AND id=ANY($2::text[]) AND meta->>'doc_id'=id AND meta->>'document_id'<>''"
	_, err = db.Exec(ctx, "DELETE FROM "+table+" WHERE meta->>'dataset_id'=$1 AND NOT (id=ANY($2::text[])) AND ("+exact+")=$3", k.Dataset, ids, len(ids))
	if len(ids) == 0 && holoMissing(err) {
		return nil
	}
	if err != nil {
		return vectorDBError(ctx, err)
	}
	var seen, total int
	err = db.QueryRow(ctx, "SELECT ("+exact+"),count(*) FROM "+table+" WHERE meta->>'dataset_id'=$1", k.Dataset, ids).Scan(&seen, &total)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	if seen != len(ids) || total != seen {
		return domain.ErrVectorStore
	}
	return nil
}

func (v *Hologres) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	// Pin the projection. The Python SDK's SELECT * returns the embedding
	// as its final column when return_all_columns is set.
	expr, arg, filter, order := "TEXT_SEARCH(text,$1)", q.Text, " AND TEXT_SEARCH(text,$1)>0", " DESC"
	if len(q.Vector) > 0 {
		arg, err = holoVector(q.Vector)
		if err != nil {
			return nil, err
		}
		expr, filter, order = v.distanceFunction()+"(embedding,$1::text::float4[])", "", " ASC"
	}
	stmt := "SELECT id,text,meta," + expr + " AS rank_value FROM " + table + " WHERE meta->>'dataset_id'=$2" + filter +
		" AND ($3::text[] IS NULL OR meta->>'document_id'=ANY($3::text[])) ORDER BY rank_value" + order + " LIMIT $4"
	rows, err := db.Query(ctx, stmt, arg, k.Dataset, q.Documents, q.Limit)
	if holoMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	defer rows.Close()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		if err := rows.Scan(&id, &p.Content, &p.VectorMetadata, &p.Score); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if id == "" || id != p.Node || p.Dataset != k.Dataset || p.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		if len(q.Vector) > 0 {
			p.Score = 1 - p.Score
			if p.Score < q.Threshold {
				continue
			}
		}
		out = append(out, p)
	}
	return out, vectorDBError(ctx, rows.Err())
}
