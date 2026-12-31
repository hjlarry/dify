package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	go_ora "github.com/sijms/go-ora/v2"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

type Oracle struct {
	User, DSN, ConfigDir, WalletLocation string
	Password, WalletPassword             string `json:"-"`
	Autonomous                           bool
	mu                                   sync.Mutex
	db                                   *sql.DB
}

func (v *Oracle) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db != nil {
		_ = v.db.Close()
		v.db = nil
	}
}

// Wallet archives contain several aliases for the same database with
// different service levels. Preserve the entire selected descriptor.
func oracleAlias(configDir, alias string) (string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "tnsnames.ora"))
	if err != nil {
		return "", domain.ErrVectorRoute
	}
	var descriptor strings.Builder
	depth := 0
	selected := false
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if !selected {
			names, tail, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			for name := range strings.SplitSeq(names, ",") {
				if strings.EqualFold(strings.TrimSpace(name), alias) {
					selected = true
					break
				}
			}
			if !selected {
				continue
			}
			line = strings.TrimSpace(tail)
		}
		if line == "" {
			continue
		}
		descriptor.WriteString(line)
		depth += strings.Count(line, "(") - strings.Count(line, ")")
		if depth == 0 && strings.HasPrefix(descriptor.String(), "(") {
			return descriptor.String(), nil
		}
		if depth <= 0 {
			break
		}
	}
	return "", domain.ErrVectorRoute
}

var oracleProtocol = regexp.MustCompile(`(?i)\(\s*protocol\s*=\s*(\w+)\s*\)`)

func (v *Oracle) connectionString() (string, error) {
	dsn := strings.TrimSpace(v.DSN)
	if v.User == "" || v.Password == "" || dsn == "" || v.Autonomous && (v.ConfigDir == "" || v.WalletLocation == "" || v.WalletPassword == "") {
		return "", domain.ErrVectorRoute
	}
	options := url.Values{"CONNECTION TIMEOUT": {"10"}, "TIMEOUT": {"120"}}
	conn := url.URL{Scheme: "oracle", User: url.UserPassword(v.User, v.Password)}
	if !strings.HasPrefix(dsn, "(") && !strings.Contains(dsn, "/") && v.ConfigDir != "" {
		var err error
		dsn, err = oracleAlias(v.ConfigDir, dsn)
		if err != nil {
			return "", err
		}
	}
	secure := false
	if strings.HasPrefix(dsn, "(") {
		protocols := oracleProtocol.FindAllStringSubmatch(dsn, -1)
		if len(protocols) == 0 {
			return "", domain.ErrVectorRoute
		}
		secure = strings.EqualFold(protocols[0][1], "tcps")
		for _, p := range protocols {
			if !strings.EqualFold(p[1], protocols[0][1]) || !secure && !strings.EqualFold(p[1], "tcp") {
				return "", domain.ErrVectorRoute
			}
		}
		conn.Host = ":0"
		options.Set("connStr", dsn)
	} else {
		if !strings.Contains(dsn, "://") {
			dsn = "tcp://" + strings.TrimPrefix(dsn, "//")
		}
		u, err := url.Parse(dsn)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "tcp" && u.Scheme != "tcps" || !collectionName.MatchString(strings.TrimPrefix(u.Path, "/")) {
			return "", domain.ErrVectorRoute
		}
		port := u.Port()
		if port == "" {
			port = "1521"
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", domain.ErrVectorRoute
		}
		secure = u.Scheme == "tcps"
		conn.Host = net.JoinHostPort(u.Hostname(), port)
		conn.Path = u.Path
	}
	if secure {
		options.Set("SSL", "true")
		options.Set("SSL VERIFY", "true")
	}
	if v.Autonomous {
		if !secure {
			return "", domain.ErrVectorRoute
		}
		options.Set("WALLET", v.WalletLocation)
		options.Set("WALLET PASSWORD", v.WalletPassword)
	}
	conn.RawQuery = options.Encode()
	return conn.String(), nil
}

type oracleTable struct {
	db            *sql.DB
	name, dataset string
}

func (v *Oracle) open(k domain.Index) (oracleTable, error) {
	table := "EMBEDDING_" + k.Collection
	if k.Backend != "oracle" || k.Tenant == "" || k.Dataset == "" || k.Collection == "" || len("IDX_DOCS_")+len(table) > 128 || !milvusName.MatchString(table) {
		return oracleTable{}, domain.ErrVectorRoute
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.db == nil {
		dsn, err := v.connectionString()
		if err != nil {
			return oracleTable{}, err
		}
		v.db = sql.OpenDB(go_ora.NewConnector(dsn))
		v.db.SetMaxOpenConns(5)
		v.db.SetConnMaxIdleTime(5 * time.Minute)
	}
	return oracleTable{v.db, strings.ToUpper(table), k.Dataset}, nil
}

func (c oracleTable) exists(ctx context.Context) (bool, error) {
	var n int
	err := c.db.QueryRowContext(ctx, "SELECT count(*) FROM user_tables WHERE table_name=:1", c.name).Scan(&n)
	return n != 0, vectorDBError(ctx, err)
}

func (c oracleTable) ensure(ctx context.Context) error {
	if _, err := c.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+c.name+" (id varchar2(100),text CLOB NOT NULL,meta JSON,embedding vector NOT NULL)"); err != nil {
		return vectorDBError(ctx, err)
	}
	_, err := c.db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS IDX_DOCS_"+c.name+" ON "+c.name+`(text) INDEXTYPE IS CTXSYS.CONTEXT PARAMETERS ('FILTER CTXSYS.NULL_FILTER SECTION GROUP CTXSYS.HTML_SECTION_GROUP LEXER world_lexer')`)
	return vectorDBError(ctx, err)
}

const oracleScope = `JSON_VALUE(meta,'$.dataset_id')`
const oracleNode = `JSON_VALUE(meta,'$.doc_id')`

func oracleJSON(value any) (go_ora.Clob, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return go_ora.Clob{}, domain.ErrEmbedding
	}
	return go_ora.Clob{String: string(raw), Valid: true}, nil
}

// Pass one JSON array to avoid Oracle's expression-list limit and keep
// document IDs and long migration batches out of the SQL text.
func oracleIDs(bind string) string {
	return ` IN (SELECT item FROM JSON_TABLE(` + bind + `,'$[*]' ERROR ON ERROR COLUMNS (item VARCHAR2(4000) PATH '$')))`
}

func (c oracleTable) mutate(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	// 1.21.1 has no primary key. Serialize the ownership check and
	// replacement so concurrent retries cannot create duplicate points.
	if _, err = tx.ExecContext(ctx, "LOCK TABLE "+c.name+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return vectorDBError(ctx, err)
	}
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return vectorDBError(ctx, err)
	}
	// Legacy CONTEXT indexes use manual sync. An error after commit is
	// retryable because every operation above is idempotent.
	_, err = c.db.ExecContext(ctx, "BEGIN CTX_DDL.SYNC_INDEX(:1); END;", "IDX_DOCS_"+c.name)
	return vectorDBError(ctx, err)
}

func (c oracleTable) remove(ctx context.Context, tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	values, err := oracleJSON(ids)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM "+c.name+" WHERE "+oracleScope+"=:1 AND id"+oracleIDs(":2"), c.dataset, values)
	return vectorDBError(ctx, err)
}

func (v *Oracle) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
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
	if err = c.ensure(ctx); err != nil {
		return err
	}
	return c.mutate(ctx, func(tx *sql.Tx) error {
		values, err := oracleJSON(ids)
		if err != nil {
			return err
		}
		var conflicts int
		check := "SELECT count(*) FROM " + c.name + " WHERE id" + oracleIDs(":1") + " AND (" + oracleScope + " IS NULL OR " + oracleScope + "<>:2)"
		if err = tx.QueryRowContext(ctx, check, values, c.dataset).Scan(&conflicts); err != nil {
			return vectorDBError(ctx, err)
		}
		if conflicts != 0 {
			return domain.ErrVectorStore
		}
		var dim int
		err = tx.QueryRowContext(ctx, "SELECT VECTOR_DIMENSION_COUNT(embedding) FROM "+c.name+" WHERE "+oracleScope+"=:1 FETCH FIRST 1 ROW ONLY", c.dataset).Scan(&dim)
		if err != nil && err != sql.ErrNoRows {
			return vectorDBError(ctx, err)
		}
		if dim != 0 && dim != len(points[0].Vector) {
			return domain.ErrEmbedding
		}
		if err = c.remove(ctx, tx, ids); err != nil {
			return err
		}
		// The native go-ora v2.9.0 vector encoder turns +0 into NaN.
		// Parse a CLOB as FLOAT64 to preserve zeros and large embeddings.
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+c.name+" (id,text,meta,embedding) VALUES (:1,NVL(:2,EMPTY_CLOB()),JSON(:3),TO_VECTOR(:4,*,FLOAT64))")
		if err != nil {
			return vectorDBError(ctx, err)
		}
		defer func() { _ = stmt.Close() }()
		for _, p := range points {
			meta, err := oracleJSON(p.VectorMetadata)
			if err != nil {
				return err
			}
			vector, err := oracleJSON(p.Vector)
			if err != nil {
				return err
			}
			if _, err = stmt.ExecContext(ctx, p.Node, go_ora.Clob{String: p.Content, Valid: true}, meta, vector); err != nil {
				return vectorDBError(ctx, err)
			}
		}
		return nil
	})
}

func (v *Oracle) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *Oracle) Delete(ctx context.Context, k domain.Index, ids []string) error {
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
	return c.mutate(ctx, func(tx *sql.Tx) error { return c.remove(ctx, tx, ids) })
}

func (v *Oracle) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(k)
	if err != nil {
		return err
	}
	inventory, err := newVectorInventory(nodes)
	if err != nil {
		return err
	}
	if ok, err := c.exists(ctx); err != nil || !ok {
		if err == nil && len(nodes) != 0 {
			return domain.ErrVectorStore
		}
		return err
	}
	return c.mutate(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,"+oracleNode+" FROM "+c.name+" WHERE "+oracleScope+"=:1", c.dataset)
		if err != nil {
			return vectorDBError(ctx, err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, node string
			if err = rows.Scan(&id, &node); err != nil {
				return vectorDBError(ctx, err)
			}
			if node != id || inventory.observe(id) != nil {
				return domain.ErrVectorStore
			}
		}
		if err = rows.Err(); err != nil {
			return vectorDBError(ctx, err)
		}
		stale, err := inventory.staleIDs()
		if err != nil {
			return err
		}
		return c.remove(ctx, tx, stale)
	})
}

func (v *Oracle) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 {
		return nil, domain.ErrVectorStore
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	args := []any{}
	fields := "SELECT id,text,JSON_SERIALIZE(meta RETURNING CLOB),"
	where := oracleScope + "=:2"
	order := "distance"
	semantic := len(q.Vector) > 0
	if semantic {
		vector, err := oracleJSON(q.Vector)
		if err != nil {
			return nil, err
		}
		fields += "VECTOR_DISTANCE(embedding,(SELECT TO_VECTOR(:1,*,FLOAT64) FROM dual),COSINE) AS distance"
		args = append(args, vector)
	} else {
		expression, err := keyword.OracleText(q.Text)
		if err != nil {
			return nil, domain.ErrVectorStore
		}
		if expression == "" {
			return nil, nil
		}
		fields += "SCORE(1)"
		where = "CONTAINS(text,:1,1)>0 AND " + where
		order = "SCORE(1) DESC"
		args = append(args, expression)
	}
	args = append(args, c.dataset)
	if len(q.Documents) > 0 {
		docs, err := oracleJSON(q.Documents)
		if err != nil {
			return nil, err
		}
		where += ` AND JSON_VALUE(meta,'$.document_id')` + oracleIDs(":3")
		args = append(args, docs)
	}
	query := fields + " FROM " + c.name + " WHERE " + where + " ORDER BY " + order + " FETCH FIRST " + strconv.Itoa(q.Limit) + " ROWS ONLY"
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		var raw []byte
		var distance sql.NullFloat64
		if err = rows.Scan(&id, &p.Content, &raw, &distance); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if json.Unmarshal(raw, &p.VectorMetadata) != nil || p.Node != id || id == "" || p.Dataset != c.dataset || p.Document == "" || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			return nil, domain.ErrVectorStore
		}
		if semantic {
			p.Score = 1 - distance.Float64
			if !distance.Valid || !(p.Score >= q.Threshold) {
				continue
			}
		}
		out = append(out, p)
	}
	return out, vectorDBError(ctx, rows.Err())
}
