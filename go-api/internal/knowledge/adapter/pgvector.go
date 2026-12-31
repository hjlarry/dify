package adapter

import (
	"cmp"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// VectorDatabase owns a pool independent of the application database. Only open it
// when a dataset actually routes to this backend, including grandfathered ones.
type VectorDatabase struct {
	Host, User, Database, Schema string
	Password                     string `json:"-"`
	Port, Min, Max               int

	mu   sync.Mutex
	pool *pgxpool.Pool
}

type PGVector struct {
	VectorDatabase
	Bigm     bool
	Backend  string
	EnablePQ bool
}

func (v *VectorDatabase) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pool != nil {
		v.pool.Close()
		v.pool = nil
	}
}

func (v *PGVector) open(ctx context.Context, k domain.Index) (*pgxpool.Pool, string, error) {
	if k.Backend != cmp.Or(v.Backend, "pgvector") || k.Tenant == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) {
		return nil, "", domain.ErrVectorRoute
	}
	switch k.Backend {
	case "pgvector", "opengauss", "vastbase":
	default:
		return nil, "", domain.ErrVectorRoute
	}
	db, err := v.connect(ctx)
	// Python used unquoted table identifiers. Preserve PostgreSQL case folding.
	return db, pgx.Identifier{"embedding_" + strings.ToLower(k.Collection)}.Sanitize(), err
}
func (v *VectorDatabase) connect(ctx context.Context) (*pgxpool.Pool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pool == nil {
		if v.Host == "" || v.User == "" || v.Password == "" || v.Database == "" || v.Port < 1 || v.Port > 65535 || v.Min < 1 || v.Max < v.Min || v.Max > 2147483647 {
			return nil, domain.ErrVectorRoute
		}
		args := url.Values{"host": {v.Host}, "port": {strconv.Itoa(v.Port)}, "user": {v.User}, "password": {v.Password}, "dbname": {v.Database}, "pool_min_conns": {strconv.Itoa(v.Min)}, "pool_max_conns": {strconv.Itoa(v.Max)}}
		if v.Schema != "" {
			if !collectionName.MatchString(v.Schema) {
				return nil, domain.ErrVectorRoute
			}
			args.Set("options", "-c search_path="+pgx.Identifier{v.Schema}.Sanitize())
		}
		pool, err := pgxpool.New(ctx, "postgres://?"+args.Encode())
		if err != nil {
			return nil, domain.ErrVectorRoute
		}
		v.pool = pool
	}
	return v.pool, nil
}
func vectorDBError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return domain.ErrVectorStore
}

func (v *PGVector) ensure(ctx context.Context, tx pgx.Tx, k domain.Index, table string, dim int) error {
	// Match 1.21.1 index names so switching runtimes never builds a second HNSW index.
	hash := fmt.Sprintf("%x", md5.Sum([]byte("embedding_"+k.Collection)))[:8]
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", table); err != nil {
		return err
	}
	if err := ensureVectorExtension(ctx, tx, "vector"); err != nil {
		return err
	}
	ddl := []string{fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id uuid PRIMARY KEY,text text NOT NULL,meta jsonb NOT NULL,embedding vector(%d) NOT NULL) USING heap`, table, dim)}
	if dim <= 2000 {
		ddl = append(ddl, "CREATE INDEX IF NOT EXISTS embedding_cosine_v1_idx_"+hash+" ON "+table+" USING hnsw (embedding vector_cosine_ops) WITH (m=16,ef_construction=64)")
	}
	if v.Bigm {
		ddl = append(ddl, "CREATE INDEX IF NOT EXISTS bigm_idx_"+hash+" ON "+table+" USING gin (text gin_bigm_ops)")
	}
	for _, stmt := range ddl {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (v *PGVector) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	dim := len(points[0].Vector)
	stmt := `INSERT INTO ` + table + ` AS old (id,text,meta,embedding) VALUES ($1::text::uuid,$2,$3,$4::text::vector)
 ON CONFLICT(id) DO UPDATE SET text=excluded.text,meta=excluded.meta,embedding=excluded.embedding
 WHERE old.meta->>'dataset_id'=excluded.meta->>'dataset_id'`
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if dim == 0 {
			return domain.ErrVectorStore
		}
		if k.Backend != "pgvector" {
			return v.writeGauss(ctx, tx, k, table, points)
		}
		if err := v.ensure(ctx, tx, k, table, dim); err != nil {
			return err
		}
		var batch pgx.Batch
		for _, p := range points {
			if p.Dataset != k.Dataset || p.Document == "" || p.Node == "" || len(p.Vector) != dim {
				return domain.ErrVectorStore
			}
			vec, e := json.Marshal(p.Vector)
			if e != nil {
				return e
			}
			batch.Queue(stmt, p.Node, p.Content, p.VectorMetadata, string(vec)).Exec(func(tag pgconn.CommandTag) error {
				if tag.RowsAffected() != 1 {
					return domain.ErrVectorStore
				}
				return nil
			})
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
	return vectorDBError(ctx, err)
}

func (v *PGVector) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "DELETE FROM "+table+" WHERE id=ANY($1::text[]::uuid[]) AND meta->>'dataset_id'=$2", ids, k.Dataset)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v *PGVector) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 {
		return nil, nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	stmt, value, err := v.searchStatement(k.Backend, table, q)
	if err != nil {
		return nil, err
	}
	semantic := len(q.Vector) > 0
	var out []domain.Point
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if k.Backend == "opengauss" && v.EnablePQ && semantic && len(q.Vector) <= 2000 {
			if _, e := tx.Exec(ctx, "SET LOCAL hnsw_earlystop_threshold = 320"); e != nil {
				return e
			}
		}
		if v.Bigm && !semantic {
			if _, e := tx.Exec(ctx, "SET LOCAL pg_bigm.similarity_limit TO 0.000001"); e != nil {
				return e
			}
		}
		rows, e := tx.Query(ctx, stmt, value, k.Dataset, q.Documents, q.Limit)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.Point
			if e := rows.Scan(&p.VectorMetadata, &p.Content, &p.Score); e != nil {
				return e
			}
			if !semantic || p.Score >= q.Threshold {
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

func (v *PGVector) searchStatement(backend, table string, q domain.VectorQuery) (string, string, error) {
	value := "'" + q.Text + "'"
	score, condition, order := "ts_rank(to_tsvector(coalesce(text,'')),plainto_tsquery($1))", "to_tsvector(text) @@ plainto_tsquery($1)", "score DESC"
	semantic := len(q.Vector) > 0
	if semantic {
		vector, e := json.Marshal(q.Vector)
		if e != nil {
			return "", "", domain.ErrVectorStore
		}
		value = string(vector)
		distance := "embedding <=> $1::text::" + pgEmbeddingType(backend)
		score, condition, order = "1-("+distance+")", "true", distance
	} else if backend == "vastbase" {
		value = q.Text
		score, condition, order = "bm25_score()", "text @~@ $1", "score DESC NULLS LAST"
	} else if backend == "opengauss" {
		value = q.Text
	} else if v.Bigm {
		score, condition = "bigm_similarity(unistr($1),coalesce(text,''))", "text =% unistr($1)"
	}
	stmt := "SELECT meta,text," + score + " AS score FROM " + table + " WHERE " + condition + " AND meta->>'dataset_id'=$2 AND ($3::text[] IS NULL OR meta->>'document_id'=ANY($3::text[])) ORDER BY " + order + " LIMIT $4"
	return stmt, value, nil
}

func ensureVectorExtension(ctx context.Context, tx pgx.Tx, name string) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_extension WHERE extname=$1)", name).Scan(&exists); err != nil || exists {
		return err
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", "dify-pg"+name+"-extension"); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS "+pgx.Identifier{name}.Sanitize())
	return err
}

func pgArrayVector(vec []float64) (string, error) {
	raw, err := json.Marshal(vec)
	if err != nil || len(vec) == 0 {
		return "", domain.ErrEmbedding
	}
	raw[0], raw[len(raw)-1] = '{', '}'
	return string(raw), nil
}

func missingVectorTable(err error) bool {
	var sqlErr *pgconn.PgError
	return errors.As(err, &sqlErr) && sqlErr.Code == "42P01"
}

func pgArrayResults(ctx context.Context, rows pgx.Rows, dataset string, q domain.VectorQuery) ([]domain.Point, error) {
	defer rows.Close()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		if err := rows.Scan(&id, &p.Content, &p.VectorMetadata, &p.Score); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if id == "" || id != p.Node || p.Dataset != dataset || p.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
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
