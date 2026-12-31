package adapter

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// MySQLVector connects to the dataset's vector store, independently of
// the PostgreSQL application database.
type MySQLVector struct {
	Backend, Host, User, Database string
	Password                      string `json:"-"`
	Port                          int
	CAFile                        string
	FullText                      bool
	Metric                        string
	HNSWM                         int
	OceanBase                     OceanBaseOptions
	Charset                       string
	MaxConnections                int

	mu   sync.Mutex
	pool *sql.DB
}

func (v *MySQLVector) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pool != nil {
		_ = v.pool.Close()
		v.pool = nil
	}
}

type mysqlCollection struct {
	*sql.Conn
	table, dataset                 string
	backend, content, vector, meta string
	fullText                       bool
	metric                         string
	hnswM                          int
	batch                          int
	ocean                          OceanBaseOptions
}

func (v *MySQLVector) connector(database string) (driver.Connector, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = v.User, v.Password, database
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(v.Host, strconv.Itoa(v.Port))
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 10*time.Second, 120*time.Second, 30*time.Second
	cfg.InterpolateParams = true
	if v.Backend == "alibabacloud_mysql" && v.Charset != "" {
		switch strings.ToLower(v.Charset) {
		case "utf8", "utf8mb3", "utf8mb4":
			if err := cfg.Apply(mysql.Charset(v.Charset, "")); err != nil {
				return nil, domain.ErrVectorRoute
			}
		default:
			return nil, domain.ErrVectorRoute
		}
	}
	if v.Backend == "tidb_vector" || v.CAFile != "" {
		cfg.TLS = &tls.Config{ServerName: v.Host, MinVersion: tls.VersionTLS12}
		if v.CAFile != "" {
			pem, err := os.ReadFile(v.CAFile)
			cfg.TLS.RootCAs = x509.NewCertPool()
			if err != nil || !cfg.TLS.RootCAs.AppendCertsFromPEM(pem) {
				return nil, domain.ErrVectorRoute
			}
		}
	}
	return mysql.NewConnector(cfg)
}

func (v *MySQLVector) connect(ctx context.Context, write bool) (*sql.Conn, error) {
	v.mu.Lock()
	if v.pool == nil {
		connector, err := v.connector(v.Database)
		if err != nil {
			v.mu.Unlock()
			return nil, domain.ErrVectorRoute
		}
		v.pool = sql.OpenDB(connector)
		if v.MaxConnections > 0 {
			v.pool.SetMaxOpenConns(v.MaxConnections)
		} else {
			v.pool.SetMaxOpenConns(8)
		}
		if v.Backend == "oceanbase" && v.OceanBase.PoolSize > 0 {
			v.pool.SetMaxIdleConns(v.OceanBase.PoolSize)
			total := v.OceanBase.PoolSize + v.OceanBase.MaxOverflow
			if v.OceanBase.MaxOverflow == -1 {
				total = 0
			}
			v.pool.SetMaxOpenConns(total)
			v.pool.SetConnMaxLifetime(time.Hour)
		}
		v.pool.SetConnMaxIdleTime(5 * time.Minute)
	}
	db := v.pool
	v.mu.Unlock()
	conn, err := db.Conn(ctx)
	var code *mysql.MySQLError
	if write && v.Backend == "matrixone" && errors.As(err, &code) && code.Number == 1049 {
		// mo-vector provisions the configured database on first use.
		connector, e := v.connector("")
		if e != nil {
			return nil, domain.ErrVectorRoute
		}
		init := sql.OpenDB(connector)
		defer func() { _ = init.Close() }()
		if _, e = init.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+v.Database+"`"); e != nil {
			return nil, vectorDBError(ctx, e)
		}
		conn, err = db.Conn(ctx)
	}
	return conn, vectorDBError(ctx, err)
}

func (v *MySQLVector) open(ctx context.Context, k domain.Index, write bool) (mysqlCollection, error) {
	if (k.Backend != v.Backend && (k.Backend != "seekdb" || v.Backend != "oceanbase")) || k.Tenant == "" || k.Dataset == "" || v.Host == "" || v.Port < 1 || v.Port > 65535 || v.User == "" || !collectionName.MatchString(v.Database) || !collectionName.MatchString(k.Collection) {
		return mysqlCollection{}, domain.ErrVectorRoute
	}
	c := mysqlCollection{table: "`" + strings.ToLower(k.Collection) + "`", dataset: k.Dataset, backend: v.Backend, fullText: v.FullText, meta: "meta", batch: 64, metric: v.Metric, hnswM: v.HNSWM}
	switch v.Backend {
	case "matrixone":
		if v.Password == "" {
			return mysqlCollection{}, domain.ErrVectorRoute
		}
		c.content, c.vector, c.metric = "document", "embedding", "l2"
	case "tidb_vector":
		c.content, c.vector, c.metric = "text", "vector", "cosine"
	case "alibabacloud_mysql":
		c.content, c.vector = "text", "embedding"
		if c.metric == "" {
			c.metric = "cosine"
		}
		if c.hnswM == 0 {
			c.hnswM = 6
		}
		if (c.metric != "cosine" && c.metric != "euclidean") || c.hnswM < 1 || v.MaxConnections < 0 {
			return mysqlCollection{}, domain.ErrVectorRoute
		}
	case "oceanbase":
		c.content, c.vector, c.meta = "text", "vector", "metadata"
		if err := c.configureOceanBase(v.OceanBase); err != nil {
			return mysqlCollection{}, err
		}
	default:
		return mysqlCollection{}, domain.ErrVectorRoute
	}
	conn, err := v.connect(ctx, write)
	c.Conn = conn
	return c, err
}

func (c mysqlCollection) datasetFilter() string {
	return "JSON_UNQUOTE(JSON_EXTRACT(" + c.meta + ",'$.dataset_id'))=?"
}
func (c mysqlCollection) documentField() string {
	if c.backend == "tidb_vector" {
		return "document_id"
	}
	return "JSON_UNQUOTE(JSON_EXTRACT(" + c.meta + ",'$.document_id'))"
}

func (c mysqlCollection) ensure(ctx context.Context, dim int) error {
	switch c.backend {
	case "alibabacloud_mysql":
		return c.ensureAlibabaCloud(ctx, dim)
	case "oceanbase":
		return c.ensureOceanBase(ctx, dim)
	case "tidb_vector":
		return c.ensureTiDB(ctx, dim)
	}
	statements := []string{
		"SET experimental_ivf_index=1", "SET experimental_fulltext_index=1",
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
 id VARCHAR(36) PRIMARY KEY, embedding VECF64(%d) NOT NULL, document TEXT, meta JSON,
 create_time DATETIME DEFAULT CURRENT_TIMESTAMP, update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 KEY vec_idx_embedding USING ivfflat (embedding) LISTS=1000 OP_TYPE 'vector_l2_ops',
 FULLTEXT ftidx_document(document), FULLTEXT ftidx_meta(meta) WITH PARSER json
 )`, c.table, dim)}
	for _, stmt := range statements {
		if _, err := c.ExecContext(ctx, stmt); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func sqlIDList(args *[]any, ids []string) string {
	for _, id := range ids {
		*args = append(*args, id)
	}
	return "(" + strings.Repeat("?,", len(ids)-1) + "?)"
}

func (c mysqlCollection) missingTable(err error) bool {
	var code *mysql.MySQLError
	if !errors.As(err, &code) {
		return false
	}
	// MatrixOne 2.1 reports absent tables as a parser error.
	return code.Number == 1146 || code.Number == 1064 && strings.Contains(code.Message, "table \""+strings.Trim(c.table, "`")+"\" does not exist")
}

func (c mysqlCollection) remove(ctx context.Context, tx *sql.Tx, ids []string) error {
	for batch := range slices.Chunk(ids, 256) {
		args := []any{c.dataset}
		stmt := "DELETE FROM " + c.table + " WHERE " + c.datasetFilter() + " AND id IN " + sqlIDList(&args, batch)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			if c.missingTable(err) {
				return errNoCollection
			}
			return vectorDBError(ctx, err)
		}
	}
	return nil
}

func (v *MySQLVector) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if len(id) > 36 {
			return domain.ErrEmbedding
		}
	}
	c, err := v.open(ctx, k, true)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if err = c.ensure(ctx, len(points[0].Vector)); err != nil {
		return err
	}
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	// A colliding ID belonging to another dataset is left in place. Its
	// primary key rejects the insert and rolls back the entire replacement.
	if err = c.remove(ctx, tx, ids); err != nil {
		return err
	}
	values := "(?,?,?,?),"
	if c.backend == "alibabacloud_mysql" {
		values = "(?,?,?,VEC_FromText(?)),"
	}
	for batch := range slices.Chunk(points, c.batch) {
		args := make([]any, 0, 4*len(batch))
		for _, p := range batch {
			vec, err := json.Marshal(p.Vector)
			if err != nil {
				return domain.ErrEmbedding
			}
			meta, err := json.Marshal(p.VectorMetadata)
			if err != nil {
				return domain.ErrVectorStore
			}
			args = append(args, p.Node, p.Content, string(meta), string(vec))
		}
		stmt := "INSERT INTO " + c.table + " (id," + c.content + "," + c.meta + "," + c.vector + ") VALUES " + strings.TrimSuffix(strings.Repeat(values, len(batch)), ",")
		if _, err = tx.ExecContext(ctx, stmt, args...); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return vectorDBError(ctx, err)
	}
	if c.backend == "oceanbase" && c.ocean.RefreshThreshold > 0 && len(points) >= c.ocean.RefreshThreshold {
		// As in pyobvector, refreshing a committed index is best effort.
		_, _ = c.ExecContext(ctx, "CALL DBMS_VECTOR.REFRESH_INDEX('vector_index', ?, '', 10000)", strings.Trim(c.table, "\x60"))
	}
	return nil
}

func (v *MySQLVector) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = c.remove(ctx, tx, ids); err != nil {
		if errors.Is(err, errNoCollection) {
			return nil
		}
		return err
	}
	return vectorDBError(ctx, tx.Commit())
}

func (v *MySQLVector) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 {
		return nil, domain.ErrVectorStore
	}
	if len(q.Vector) == 0 && (q.Text == "" || (v.Backend == "tidb_vector" || v.Backend == "oceanbase") && !v.FullText) {
		return nil, nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	rows, err := c.searchRows(ctx, q)
	if err != nil || rows == nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		var raw []byte
		var distance sql.NullFloat64
		if err := rows.Scan(&id, &p.Content, &raw, &distance); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if json.Unmarshal(raw, &p.VectorMetadata) != nil || p.Node == "" || p.Document == "" || id != p.Node || p.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		if !distance.Valid {
			// A nullable distance has no ranking (e.g. an unusable embedding).
			continue
		}
		p.Score = c.score(distance.Float64, len(q.Vector) > 0)
		if p.Score >= q.Threshold {
			out = append(out, p)
		}
	}
	return out, vectorDBError(ctx, rows.Err())
}

func (v *MySQLVector) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v *MySQLVector) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	pending := make(map[string]bool, len(nodes))
	for _, id := range nodes {
		if id == "" || pending[id] {
			return domain.ErrVectorStore
		}
		pending[id] = true
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT id,"+c.meta+" FROM "+c.table+" WHERE "+c.datasetFilter(), c.dataset)
	if err != nil {
		if len(nodes) == 0 && c.missingTable(err) {
			return nil
		}
		return vectorDBError(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	var stale []string
	for rows.Next() {
		var id string
		var data []byte
		var m domain.VectorMetadata
		if err := rows.Scan(&id, &data); err != nil {
			return vectorDBError(ctx, err)
		}
		if json.Unmarshal(data, &m) != nil || id == "" || id != m.Node || m.Dataset != k.Dataset || m.Document == "" {
			return domain.ErrVectorStore
		}
		if pending[id] {
			delete(pending, id)
		} else {
			stale = append(stale, id)
		}
	}
	if err := rows.Err(); err != nil {
		return vectorDBError(ctx, err)
	}
	if len(pending) > 0 {
		return domain.ErrVectorStore
	}
	if err = c.remove(ctx, tx, stale); err != nil {
		return err
	}
	return vectorDBError(ctx, tx.Commit())
}

func (c mysqlCollection) ensureTiDB(ctx context.Context, dim int) error {
	ft := ""
	if c.fullText {
		ft = ", FULLTEXT INDEX idx_text (text) WITH PARSER MULTILINGUAL"
	}
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	id CHAR(36) PRIMARY KEY,text TEXT NOT NULL,meta JSON NOT NULL,
	doc_id VARCHAR(64) AS (JSON_UNQUOTE(JSON_EXTRACT(meta,'$.doc_id'))) STORED,
	document_id VARCHAR(64) AS (JSON_UNQUOTE(JSON_EXTRACT(meta,'$.document_id'))) STORED,
	vector VECTOR<FLOAT>(%d) NOT NULL,create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
	update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
	KEY (doc_id), KEY (document_id), VECTOR INDEX idx_vector ((VEC_COSINE_DISTANCE(vector))) USING HNSW%s
	)`, c.table, dim, ft)
	if _, err := c.ExecContext(ctx, ddl); err != nil {
		return vectorDBError(ctx, err)
	}
	if !c.fullText {
		return nil
	}
	return c.ensureIndex(ctx, "idx_text", "FULLTEXT INDEX idx_text (text) WITH PARSER MULTILINGUAL")
}

// A pre-existing semantic-only collection may need an additional index.
// Index definitions are generated from known identifiers and validated options.
func (c mysqlCollection) ensureIndex(ctx context.Context, name, definition string) error {
	var count int
	err := c.QueryRowContext(ctx, "SELECT COUNT(1) FROM INFORMATION_SCHEMA.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND INDEX_NAME=?", strings.Trim(c.table, "`"), name).Scan(&count)
	if err != nil || count != 0 {
		return vectorDBError(ctx, err)
	}
	_, err = c.ExecContext(ctx, "ALTER TABLE "+c.table+" ADD "+definition)
	var code *mysql.MySQLError
	if errors.As(err, &code) && code.Number == 1061 {
		return nil
	}
	return vectorDBError(ctx, err)
}

// The names and expressions come from the adapter. User queries, vectors and
// document IDs always travel as parameters.
func (c mysqlCollection) searchRows(ctx context.Context, q domain.VectorQuery) (*sql.Rows, error) {
	var expr, arg, filter, order string
	if len(q.Vector) != 0 {
		vec, err := json.Marshal(q.Vector)
		if err != nil {
			return nil, domain.ErrEmbedding
		}
		arg = string(vec)
		order = " ORDER BY distance ASC"
		switch c.backend {
		case "matrixone":
			// The pinned mo-vector client always uses L2.
			expr = "l2_distance(embedding,?)"
		case "tidb_vector":
			expr = "VEC_COSINE_DISTANCE(vector,?)"
		case "alibabacloud_mysql":
			expr = "VEC_DISTANCE_COSINE(embedding,VEC_FromText(?))"
			if c.metric == "euclidean" {
				expr = "VEC_DISTANCE_EUCLIDEAN(embedding,VEC_FromText(?))"
			}
		case "oceanbase":
			if c.ocean.EFSearch > 0 {
				if _, err := c.ExecContext(ctx, "SET @@ob_hnsw_ef_search = ?", c.ocean.EFSearch); err != nil {
					return nil, vectorDBError(ctx, err)
				}
			}
			switch c.metric {
			case "l2":
				expr = "l2_distance(vector,?)"
			case "cosine":
				expr = "cosine_distance(vector,?)"
			case "inner_product":
				expr = "inner_product(vector,?)"
			}
			order += " APPROXIMATE"
		}
	} else {
		arg = q.Text
		order = " ORDER BY distance DESC"
		switch c.backend {
		case "matrixone":
			expr, arg, order = "MATCH(document) AGAINST(? IN BOOLEAN MODE)", "+"+q.Text, ""
		case "tidb_vector":
			expr = "FTS_MATCH_WORD(?,text)"
			filter = expr
		case "alibabacloud_mysql":
			expr = "MATCH(text) AGAINST(? IN NATURAL LANGUAGE MODE)"
			filter = expr
		case "oceanbase":
			if ok, err := c.hybridOceanBase(ctx); err != nil || !ok {
				return nil, err
			}
			expr = "MATCH(text) AGAINST(?)"
			filter = expr + " > 0"
		}
	}
	args := []any{arg, c.dataset}
	stmt := "SELECT id," + c.content + "," + c.meta + "," + expr + " AS distance FROM " + c.table + " WHERE " + c.datasetFilter()
	if filter != "" {
		stmt += " AND " + filter
		args = append(args, q.Text)
	}
	if len(q.Documents) != 0 {
		stmt += " AND " + c.documentField() + " IN " + sqlIDList(&args, q.Documents)
	}
	stmt += order + " LIMIT ?"
	args = append(args, q.Limit)
	rows, err := c.QueryContext(ctx, stmt, args...)
	return rows, vectorDBError(ctx, err)
}

func (c mysqlCollection) score(value float64, semantic bool) float64 {
	if !semantic {
		if c.backend == "matrixone" {
			return 1 - value
		}
		return value
	}
	switch c.metric {
	case "l2", "euclidean":
		return 1 / (1 + value)
	case "inner_product":
		// 1.21.1 orders positive inner_product ascending, then negates it.
		return -value
	default:
		return 1 - value
	}
}
