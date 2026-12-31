package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type AnalyticSQL struct {
	VectorDatabase
	Namespace string
}

func (v *AnalyticSQL) open(ctx context.Context, k domain.Index) (*pgxpool.Pool, string, error) {
	if k.Backend != "analyticdb" || k.Tenant == "" || k.Dataset == "" || !collectionName.MatchString(k.Collection) || !collectionName.MatchString(v.Namespace) {
		return nil, "", domain.ErrVectorRoute
	}
	db, err := v.connect(ctx)
	return db, pgx.Identifier{strings.ToLower(v.Namespace), strings.ToLower(k.Collection)}.Sanitize(), err
}

// The SQL factory creates knowledgebase on its first write. Readers and
// operators with an existing database never need administrative privileges.
func (v *AnalyticSQL) ensureDatabase(ctx context.Context, db *pgxpool.Pool) error {
	err := db.Ping(ctx)
	var code *pgconn.PgError
	if !errors.As(err, &code) || code.Code != "3D000" || v.Database != "knowledgebase" {
		return err
	}
	cfg := db.Config().ConnConfig.Copy()
	cfg.Database = "postgres"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, "CREATE DATABASE knowledgebase")
	if errors.As(err, &code) && code.Code == "42P04" {
		return nil
	}
	return err
}

const analyticTSQuery = `CREATE FUNCTION public.to_tsquery_from_text(txt text, lang regconfig DEFAULT 'english'::regconfig)
 RETURNS tsquery LANGUAGE sql IMMUTABLE STRICT AS $body$
 SELECT to_tsquery(lang, COALESCE(string_agg(split_part(word, ':', 1), ' | '), ''))
 FROM (SELECT unnest(string_to_array(to_tsvector(lang, txt)::text, ' ')) AS word) tokenized
 $body$`

func (v *AnalyticSQL) ddl(k domain.Index, table string, dim int) []string {
	idx := pgx.Identifier{strings.ToLower(k.Collection) + "_embedding_idx"}.Sanitize()
	return []string{
		"CREATE SCHEMA IF NOT EXISTS " + pgx.Identifier{strings.ToLower(v.Namespace)}.Sanitize(),
		"CREATE TABLE IF NOT EXISTS " + table + " (id text PRIMARY KEY,vector real[],ref_doc_id text,page_content text,metadata_ jsonb,to_tsvector TSVECTOR) DISTRIBUTED BY (id)",
		"ALTER TABLE " + table + " ALTER COLUMN vector SET STORAGE PLAIN",
		fmt.Sprintf("CREATE INDEX %s ON %s USING ann(vector) WITH(dim='%d',distancemeasure='cosine',pq_enable=0)", idx, table, dim),
		"CREATE INDEX ON " + table + " USING gin(to_tsvector)",
	}
}

func (v *AnalyticSQL) ensure(ctx context.Context, tx pgx.Tx, k domain.Index, table string, dim int) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname=$1::text::name AND tablename=$2::text::name)", strings.ToLower(v.Namespace), strings.ToLower(k.Collection)).Scan(&exists); err != nil || exists {
		return err
	}
	// Keep any existing language configuration and function on an upgraded server.
	var parser, helper bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_ts_config WHERE cfgname='zh_cn'),EXISTS(SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public' AND p.proname='to_tsquery_from_text' AND p.pronargs=2)`).Scan(&parser, &helper); err != nil {
		return err
	}
	var setup []string
	if !parser {
		setup = append(setup, "CREATE EXTENSION IF NOT EXISTS zhparser", "CREATE TEXT SEARCH CONFIGURATION zh_cn (PARSER = zhparser)", "ALTER TEXT SEARCH CONFIGURATION zh_cn ADD MAPPING FOR n,v,a,i,e,l,x WITH simple")
	}
	if !helper {
		setup = append(setup, analyticTSQuery)
	}
	for _, s := range append(setup, v.ddl(k, table, dim)...) {
		if _, err := tx.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

const analyticalDataset = "metadata_->>'dataset_id'=$1"
const analyticalNodes = "ref_doc_id=ANY($2::text[])"

func (v *AnalyticSQL) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if err = v.ensureDatabase(ctx, db); err != nil {
		return vectorDBError(ctx, err)
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := v.ensure(ctx, tx, k, table, len(points[0].Vector)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		predicate := " WHERE " + analyticalDataset + " AND " + analyticalNodes
		rows, err := tx.Query(ctx, "SELECT id,ref_doc_id FROM "+table+predicate, k.Dataset, ids)
		if err != nil {
			return err
		}
		old := map[string]string{}
		for rows.Next() {
			var id, node string
			if err := rows.Scan(&id, &node); err != nil {
				rows.Close()
				return err
			}
			old[node] = id
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(old) > 0 {
			if _, err := tx.Exec(ctx, "DELETE FROM "+table+predicate, k.Dataset, ids); err != nil {
				return err
			}
		}
		prefix := uuid.NewString()
		stmt := "INSERT INTO " + table + " (id,ref_doc_id,vector,page_content,metadata_,to_tsvector) VALUES ($1,$2,$3::text::real[],$4,$5,to_tsvector('zh_cn',$4))"
		var batch pgx.Batch
		for i, p := range points {
			id := old[p.Node]
			if id == "" {
				id = fmt.Sprintf("%s_%d", prefix, i)
			}
			vec, err := pgArrayVector(p.Vector)
			if err != nil {
				return err
			}
			batch.Queue(stmt, id, p.Node, vec, p.Content, p.VectorMetadata)
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
	return vectorDBError(ctx, err)
}

func (v *AnalyticSQL) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "DELETE FROM "+table+" WHERE "+analyticalDataset+" AND "+analyticalNodes, k.Dataset, ids)
	if missingVectorTable(err) {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v *AnalyticSQL) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *AnalyticSQL) VerifyAndPrune(ctx context.Context, k domain.Index, ids []string) error {
	db, table, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []string{}
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var total, distinct int
		stmt := "SELECT count(*),count(DISTINCT ref_doc_id) FROM " + table + " WHERE " + analyticalDataset + " AND " + analyticalNodes + " AND metadata_->>'doc_id'=ref_doc_id"
		if err := tx.QueryRow(ctx, stmt, k.Dataset, ids).Scan(&total, &distinct); err != nil {
			return err
		}
		if total != len(ids) || distinct != total {
			return domain.ErrVectorStore
		}
		_, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE "+analyticalDataset+" AND NOT coalesce("+analyticalNodes+",false)", k.Dataset, ids)
		return err
	})
	if len(ids) == 0 && missingVectorTable(err) {
		return nil
	}
	return vectorDBError(ctx, err)
}

func (v *AnalyticSQL) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	db, table, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	arg := "'" + q.Text + "'"
	expr, order := "ts_rank(to_tsvector,public.to_tsquery_from_text($2,'zh_cn'),32)", "score DESC,id DESC"
	filter := " AND to_tsvector @@ public.to_tsquery_from_text($2,'zh_cn')"
	if len(q.Vector) > 0 {
		arg, err = pgArrayVector(q.Vector)
		if err != nil {
			return nil, err
		}
		expr, order, filter = "vector <=> $2::text::real[]", "score ASC", ""
	}
	stmt := "SELECT ref_doc_id,page_content,metadata_," + expr + " AS score FROM " + table + " WHERE " + analyticalDataset + filter +
		" AND ($3::text[] IS NULL OR metadata_->>'document_id'=ANY($3::text[])) ORDER BY " + order + " LIMIT $4"
	rows, err := db.Query(ctx, stmt, k.Dataset, arg, q.Documents, q.Limit)
	if missingVectorTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	return pgArrayResults(ctx, rows, k.Dataset, q)
}
