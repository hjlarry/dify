package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/clickzetta"
)

type ClickZetta struct {
	Config                 clickzetta.Config
	BatchSize              int
	Metric, Analyzer, Mode string
	Inverted               bool
	mu                     sync.Mutex
	db                     *sql.DB
}

func (v *ClickZetta) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db != nil {
		_ = v.db.Close()
		v.db = nil
	}
}

type clickTable struct {
	db                   *sql.DB
	name, table, dataset string
}

func (v *ClickZetta) open(k domain.Index) (clickTable, error) {
	name := strings.ReplaceAll(strings.ToLower(k.Collection), "-", "_")
	if k.Backend != "clickzetta" || k.Tenant == "" || k.Dataset == "" || !milvusName.MatchString(name) || !milvusName.MatchString(v.Config.Schema) || v.Metric != "cosine_distance" && v.Metric != "l2_distance" || v.BatchSize <= 0 || v.Inverted && (!collectionName.MatchString(v.Analyzer) || !collectionName.MatchString(v.Mode)) {
		return clickTable{}, domain.ErrVectorRoute
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db == nil {
		db, err := v.Config.Open()
		if err != nil {
			return clickTable{}, domain.ErrVectorRoute
		}
		v.db = db
	}
	return clickTable{v.db, name, v.Config.Schema + "." + name, k.Dataset}, nil
}
func (c clickTable) exists(ctx context.Context) (bool, error) {
	rows, err := c.db.QueryContext(ctx, "DESC "+c.table)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "table or view not found") {
			return false, nil
		}
		return false, vectorDBError(ctx, err)
	}
	return true, vectorDBError(ctx, rows.Close())
}
func (v *ClickZetta) ddl(c clickTable, dim int) []string {
	cmds := []string{
		"CREATE TABLE IF NOT EXISTS " + c.table + " (id STRING NOT NULL, page_content STRING NOT NULL, metadata JSON, vector VECTOR(FLOAT, " + strconv.Itoa(dim) + ") NOT NULL, PRIMARY KEY (id))",
		"CREATE VECTOR INDEX IF NOT EXISTS idx_" + c.name + "_vector ON TABLE " + c.table + `(vector) PROPERTIES ("distance.function" = "` + v.Metric + `", "scalar.type" = "f32", "m" = "16", "ef.construction" = "128")`,
	}
	if v.Inverted {
		cmds = append(cmds, "CREATE INVERTED INDEX IF NOT EXISTS idx_"+c.name+"_text ON TABLE "+c.table+` (page_content) PROPERTIES ("analyzer" = "`+v.Analyzer+`", "mode" = "`+v.Mode+`")`)
	}
	return cmds
}

const clickDataset = "json_extract_string(metadata, '$.dataset_id') = ?"
const clickDocument = "json_extract_string(metadata, '$.document_id')"

// Match on the primary key. The dataset guard belongs on UPDATE so that a
// foreign ID collision can never turn into a replacement insert.
func (c clickTable) merge(ctx context.Context, batch []domain.Point) error {
	dim := strconv.Itoa(len(batch[0].Vector))
	stmt := "MERGE INTO " + c.table + " AS dst USING ("
	row := "SELECT ? AS id, ? AS page_content, CAST(? AS JSON) AS metadata, CAST(? AS VECTOR(" + dim + ")) AS vector"
	args := make([]any, 0, len(batch)*4+1)
	stmt += row + strings.Repeat(" UNION ALL "+row, len(batch)-1)
	for _, p := range batch {
		meta, e := json.Marshal(p.VectorMetadata)
		if e != nil {
			return domain.ErrEmbedding
		}
		vec, e := json.Marshal(p.Vector)
		if e != nil {
			return domain.ErrEmbedding
		}
		args = append(args, p.Node, p.Content, string(meta), string(vec))
	}
	stmt += `) AS src ON dst.id = src.id
 WHEN MATCHED AND json_extract_string(dst.metadata, '$.dataset_id') = ?
 THEN UPDATE SET page_content=src.page_content, metadata=src.metadata, vector=src.vector
 WHEN NOT MATCHED THEN INSERT (id,page_content,metadata,vector) VALUES (src.id,src.page_content,src.metadata,src.vector)`
	_, err := c.db.ExecContext(ctx, stmt, append(args, c.dataset)...)
	return vectorDBError(ctx, err)
}

func (v *ClickZetta) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	exists, err := c.exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		for _, ddl := range v.ddl(c, len(points[0].Vector)) {
			if _, err = c.db.ExecContext(ctx, ddl); err != nil {
				return vectorDBError(ctx, err)
			}
		}
	}
	for batch := range slices.Chunk(points, v.BatchSize) {
		if err = c.merge(ctx, batch); err != nil {
			return err
		}
		// MERGE skips keys that belong to another dataset. Require every
		// intended row to be visible before acknowledging the batch.
		if _, err = c.inventory(ctx, ids[:len(batch)], true); err != nil {
			return err
		}
		ids = ids[len(batch):]
	}
	return nil
}

func (v *ClickZetta) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (c clickTable) remove(ctx context.Context, ids []string) error {
	for batch := range slices.Chunk(ids, 256) {
		args := []any{c.dataset}
		stmt := "DELETE FROM " + c.table + " WHERE " + clickDataset + " AND id IN " + sqlIDList(&args, batch)
		if _, err := c.db.ExecContext(ctx, stmt, args...); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}
func (v *ClickZetta) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	if present, e := c.exists(ctx); e != nil || !present {
		return e
	}
	return c.remove(ctx, ids)
}

func (v *ClickZetta) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(k)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		if present, e := c.exists(ctx); e != nil || !present {
			return e
		}
	}
	stale, err := c.inventory(ctx, nodes, false)
	if err != nil {
		return err
	}
	return c.remove(ctx, stale)
}

func (c clickTable) inventory(ctx context.Context, nodes []string, onlyBatch bool) ([]string, error) {
	inv, err := newVectorInventory(nodes)
	if err != nil {
		return nil, err
	}
	stmt := "SELECT id, json_extract_string(metadata, '$.doc_id') FROM " + c.table + " WHERE " + clickDataset
	args := []any{c.dataset}
	if onlyBatch {
		stmt += " AND id IN " + sqlIDList(&args, nodes)
	}
	rows, err := c.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, node string
		if err = rows.Scan(&id, &node); err != nil || id != node || inv.observe(id) != nil {
			return nil, domain.ErrVectorStore
		}
	}
	if err = rows.Err(); err != nil {
		return nil, vectorDBError(ctx, err)
	}
	return inv.staleIDs()
}

func (v *ClickZetta) query(ctx context.Context, c clickTable, q domain.VectorQuery, match bool) (*sql.Rows, error) {
	projection := "1.0"
	filter := clickDataset
	var args []any
	if len(q.Vector) > 0 {
		vec, e := json.Marshal(q.Vector)
		if e != nil {
			return nil, domain.ErrEmbedding
		}
		projection = strings.ToUpper(v.Metric) + "(vector, CAST(? AS VECTOR(" + strconv.Itoa(len(q.Vector)) + ")))"
		args = append(args, string(vec))
	}
	args = append(args, c.dataset)
	if len(q.Documents) > 0 {
		filter += " AND " + clickDocument + " IN " + sqlIDList(&args, q.Documents)
	}
	order := ""
	if len(q.Vector) > 0 {
		order = " ORDER BY distance"
		if q.Threshold > 0 {
			// The existing SQL bounds distance, then retrieval applies the normalized threshold.
			limit := q.Threshold
			if v.Metric == "cosine_distance" {
				limit = 2 - q.Threshold
			}
			filter += " AND " + projection + " < ?"
			args = append(args, args[0], limit)
		}
	} else if match {
		filter += " AND MATCH_ALL(page_content, ?)"
		args = append(args, q.Text)
	} else {
		filter += " AND page_content LIKE ? ESCAPE '\\\\'"
		args = append(args, "%"+strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(q.Text)+"%")
	}
	stmt := "SELECT id, page_content, CAST(metadata AS STRING), " + projection + " AS distance FROM " + c.table + " WHERE " + filter + order + " LIMIT " + strconv.Itoa(q.Limit)
	return c.db.QueryContext(ctx, stmt, args...)
}
func (v *ClickZetta) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 || len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	if present, e := c.exists(ctx); e != nil || !present {
		return nil, e
	}
	rows, err := v.query(ctx, c, q, v.Inverted)
	if err != nil && ctx.Err() == nil && len(q.Vector) == 0 && v.Inverted {
		rows, err = v.query(ctx, c, q, false)
	}
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		var raw []byte
		var distance float64
		if err = rows.Scan(&id, &p.Content, &raw, &distance); err != nil || json.Unmarshal(raw, &p.VectorMetadata) != nil || id == "" || id != p.Node || p.Dataset != k.Dataset || p.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			return nil, domain.ErrVectorStore
		}
		p.Score = 1
		if len(q.Vector) > 0 {
			if v.Metric == "cosine_distance" {
				p.Score = 1 - distance/2
			} else {
				p.Score = 1 / (1 + distance)
			}
			if p.Score < q.Threshold {
				continue
			}
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, vectorDBError(ctx, err)
	}
	return out, nil
}
