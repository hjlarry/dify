package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	iris "github.com/caretdev/go-irisnative"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type IRIS struct {
	Host, User, Namespace, Schema, Language string
	Password                                string `json:"-"`
	Port, MinConnections, MaxConnections    int
	TextIndex                               bool
	mu                                      sync.Mutex
	db                                      *sql.DB
}

func (v *IRIS) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db != nil {
		_ = v.db.Close()
		v.db = nil
	}
}

type irisTable struct {
	db                    *sql.DB
	schema, name, dataset string
	textIndex             bool
	language              string
}

func (c irisTable) table() string    { return c.schema + "." + c.name }
func (c irisTable) textName() string { return "idx_" + c.name + "_text" }
func (c irisTable) rank() string {
	return c.schema + "." + strings.ReplaceAll(c.name, "_", "") + "_" + strings.ReplaceAll(c.textName(), "_", "") + "Rank"
}

func (v *IRIS) open(k domain.Index) (irisTable, error) {
	if k.Backend != "iris" || k.Tenant == "" || k.Dataset == "" || k.Collection == "" || !milvusName.MatchString("EMBEDDING_"+k.Collection) || !milvusName.MatchString(v.Schema) || !collectionName.MatchString(v.Namespace) || v.Host == "" || v.User == "" || v.Password == "" || v.Port < 1 || v.Port > 65535 || v.MinConnections < 1 || v.MinConnections > v.MaxConnections || v.TextIndex && !collectionName.MatchString(v.Language) {
		return irisTable{}, domain.ErrVectorRoute
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db == nil {
		u := url.URL{Scheme: "iris", Host: net.JoinHostPort(v.Host, strconv.Itoa(v.Port)), User: url.UserPassword(v.User, v.Password), Path: "/" + v.Namespace, RawQuery: "query_timeout=120"}
		connector, err := iris.NewConnector(u.String())
		if err != nil {
			return irisTable{}, domain.ErrVectorRoute
		}
		v.db = sql.OpenDB(connector)
		v.db.SetMaxOpenConns(v.MaxConnections)
		v.db.SetMaxIdleConns(v.MinConnections)
		v.db.SetConnMaxIdleTime(5 * time.Minute)
	}
	return irisTable{v.db, v.Schema, "EMBEDDING_" + strings.ToUpper(k.Collection), k.Dataset, v.TextIndex, v.Language}, nil
}

// IRIS 2026.1 has no built-in JSON_VALUE for the 1.21.1 metadata
// stream. Match the dataset ID as a coarse filter, then decode metadata
// before counting a result. SUBSTRING materializes the CLOB as a string.
const irisMeta = "SUBSTRING(meta,1,3641144)"

func irisPattern(s string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s) + "%"
}

func (c irisTable) query(ctx context.Context, q domain.VectorQuery, offset int) (*sql.Rows, error) {
	prefix := "SELECT id,text,meta,"
	page := " OFFSET " + strconv.Itoa(offset) + " ROWS FETCH NEXT " + strconv.Itoa(irisPage) + " ROWS ONLY"
	from := " FROM " + c.table() + " WHERE " + irisMeta + " LIKE ? ESCAPE '!'"
	args := []any{irisPattern(c.dataset)}
	if len(q.Documents) > 0 && len(q.Documents) <= irisPage {
		terms := make([]string, len(q.Documents))
		for i, id := range q.Documents {
			terms[i] = irisMeta + " LIKE ? ESCAPE '!'"
			args = append(args, irisPattern(id))
		}
		from += " AND (" + strings.Join(terms, " OR ") + ")"
	}
	if len(q.Vector) > 0 {
		vector, err := json.Marshal(q.Vector)
		if err != nil {
			return nil, domain.ErrEmbedding
		}
		return c.db.QueryContext(ctx, prefix+"VECTOR_COSINE(embedding,?) AS score"+from+" ORDER BY score DESC,id"+page, append([]any{string(vector)}, args...)...)
	}
	if !c.textIndex {
		args = append(args, irisPattern(q.Text))
		return c.db.QueryContext(ctx, prefix+"0.5 AS score"+from+" AND SUBSTRING(text,1,3641144) LIKE ? ESCAPE '!' ORDER BY CHAR_LENGTH(text),id"+page, args...)
	}
	from += " AND %ID %FIND search_index(" + c.textName() + ",?)"
	args = append(args, q.Text)
	rows, err := c.db.QueryContext(ctx, prefix+c.rank()+"(%ID,?) AS score"+from+" ORDER BY score DESC,id"+page, append([]any{q.Text}, args...)...)
	if err == nil || ctx.Err() != nil {
		return rows, err
	}
	// A generated iFind Rank function may be absent from a legacy schema.
	// 1.21.1 still searches its text index, assigning a fixed score.
	return c.db.QueryContext(ctx, prefix+"0.5 AS score"+from+" ORDER BY id"+page, args...)
}

func (v *IRIS) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit < 1 {
		return nil, domain.ErrVectorStore
	}
	if len(q.Vector) == 0 && q.Text == "" {
		return nil, nil
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	var out []domain.Point
	for offset := 0; len(out) < q.Limit; offset += irisPage {
		rows, err := c.query(ctx, q, offset)
		if err == domain.ErrEmbedding {
			return nil, err
		}
		if err != nil {
			return nil, vectorDBError(ctx, err)
		}
		count := 0
		for rows.Next() {
			var p domain.Point
			var id string
			var meta []byte
			var score sql.NullFloat64
			if err = rows.Scan(&id, &p.Content, &meta, &score); err != nil {
				_ = rows.Close()
				return nil, vectorDBError(ctx, err)
			}
			count++
			if json.Unmarshal(meta, &p.VectorMetadata) != nil || p.Node != id || id == "" || p.Document == "" {
				_ = rows.Close()
				return nil, domain.ErrVectorStore
			}
			if p.Dataset != c.dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
				continue
			}
			p.Score = score.Float64
			if len(q.Vector) == 0 || score.Valid && p.Score >= q.Threshold {
				out = append(out, p)
				if len(out) == q.Limit {
					break
				}
			}
		}
		if err = rows.Close(); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if err = rows.Err(); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if count < irisPage {
			break
		}
	}
	return out, nil
}

// Bound each response. A second server fetch on a large result set
// fails in the native driver, including during a migration inventory.
const irisPage = 16

func (c irisTable) owned(ctx context.Context, tx *sql.Tx, ids []string) ([]string, error) {
	var owned []string
	after := ""
	for {
		query := "SELECT TOP " + strconv.Itoa(irisPage) + " id,meta FROM " + c.table() + " WHERE " + irisMeta + " LIKE ? ESCAPE '!'"
		args := []any{irisPattern(c.dataset)}
		if ids != nil {
			query += " AND id IN " + sqlIDList(&args, ids)
		}
		if after != "" {
			query += " AND id>?"
			args = append(args, after)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY id FOR UPDATE", args...)
		if err != nil {
			return nil, vectorDBError(ctx, err)
		}
		count := 0
		for rows.Next() {
			var id string
			var raw []byte
			if err = rows.Scan(&id, &raw); err != nil {
				_ = rows.Close()
				return nil, vectorDBError(ctx, err)
			}
			var meta domain.VectorMetadata
			if json.Unmarshal(raw, &meta) != nil || meta.Node != id || id == "" || id == after {
				_ = rows.Close()
				return nil, domain.ErrVectorStore
			}
			if meta.Dataset == c.dataset {
				owned = append(owned, id)
			}
			count++
			after = id
		}
		if err = rows.Err(); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if count < irisPage {
			return owned, nil
		}
	}
}

func (c irisTable) remove(ctx context.Context, tx *sql.Tx, ids []string) error {
	for batch := range slices.Chunk(ids, 100) {
		owned, err := c.owned(ctx, tx, batch)
		if err != nil {
			return err
		}
		if len(owned) == 0 {
			continue
		}
		var args []any
		query := "DELETE FROM " + c.table() + " WHERE id IN " + sqlIDList(&args, owned)
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v *IRIS) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	if ok, err := c.exists(ctx); err != nil || !ok {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = c.remove(ctx, tx, ids); err != nil {
		return err
	}
	return vectorDBError(ctx, tx.Commit())
}

func (v *IRIS) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *IRIS) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(k)
	if err != nil {
		return err
	}
	if ok, err := c.exists(ctx); err != nil || !ok {
		if err == nil && len(nodes) != 0 {
			return domain.ErrVectorStore
		}
		return err
	}
	inventory, err := newVectorInventory(nodes)
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	owned, err := c.owned(ctx, tx, nil)
	if err != nil {
		return err
	}
	for _, id := range owned {
		if err = inventory.observe(id); err != nil {
			return err
		}
	}
	stale, err := inventory.staleIDs()
	if err != nil {
		return err
	}
	if err = c.remove(ctx, tx, stale); err != nil {
		return err
	}
	return vectorDBError(ctx, tx.Commit())
}

func (c irisTable) exists(ctx context.Context) (bool, error) {
	var n int
	err := c.db.QueryRowContext(ctx, "SELECT count(*) FROM INFORMATION_SCHEMA.TABLES WHERE UPPER(TABLE_SCHEMA)=? AND UPPER(TABLE_NAME)=?", strings.ToUpper(c.schema), c.name).Scan(&n)
	return n != 0, vectorDBError(ctx, err)
}

func (c irisTable) ensure(ctx context.Context, dim int) error {
	ok, err := c.exists(ctx)
	if err != nil {
		return err
	}
	if !ok {
		if _, err = c.db.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+c.schema); err != nil {
			return vectorDBError(ctx, err)
		}
		if _, err = c.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+c.table()+" (id VARCHAR(255) PRIMARY KEY,text CLOB,meta CLOB,embedding VECTOR(DOUBLE,"+strconv.Itoa(dim)+"))"); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	if err = c.index(ctx, "idx_"+c.name+"_embedding", "(embedding) AS HNSW(Distance='Cosine')"); err != nil {
		return err
	}
	if c.textIndex {
		return c.index(ctx, c.textName(), "(text) AS %iFind.Index.Basic (LANGUAGE='"+c.language+"',LOWER=1,INDEXOPTION=0)")
	}
	return nil
}

func (c irisTable) index(ctx context.Context, name, definition string) error {
	exists := func() (bool, error) {
		var n int
		err := c.db.QueryRowContext(ctx, "SELECT count(*) FROM INFORMATION_SCHEMA.INDEXES WHERE TABLE_SCHEMA=? AND TABLE_NAME=? AND INDEX_NAME=?", c.schema, c.name, name).Scan(&n)
		return n > 0, vectorDBError(ctx, err)
	}
	if ok, err := exists(); err != nil || ok {
		return err
	}
	if _, err := c.db.ExecContext(ctx, "CREATE INDEX "+name+" ON "+c.table()+" "+definition); err != nil {
		if ok, _ := exists(); !ok {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v *IRIS) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	if err = c.ensure(ctx, len(points[0].Vector)); err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	// Delete only owned IDs. A foreign key collision then fails the INSERT
	// on the old primary key and rolls back all replacements in this batch.
	if err = c.remove(ctx, tx, ids); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+c.table()+" (id,text,meta,embedding) VALUES (?,?,?,?)")
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = stmt.Close() }()
	for _, p := range points {
		vector, err := json.Marshal(p.Vector)
		if err != nil {
			return domain.ErrEmbedding
		}
		// Keep the space after each colon. Python's delete_by_metadata_field
		// looks for a literal '"document_id": "..."' in the metadata CLOB.
		meta, err := json.MarshalIndent(p.VectorMetadata, "", "")
		if err != nil {
			return domain.ErrEmbedding
		}
		if _, err = stmt.ExecContext(ctx, p.Node, p.Content, strings.ReplaceAll(string(meta), "\n", ""), string(vector)); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return vectorDBError(ctx, tx.Commit())
}
