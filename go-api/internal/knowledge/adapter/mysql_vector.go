package adapter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

	mu   sync.Mutex
	pool *sql.DB
}

func (v *MySQLVector) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pool != nil {
		v.pool.Close()
		v.pool = nil
	}
}

type mysqlCollection struct {
	*sql.Conn
	table, dataset string
}

func (v *MySQLVector) config() *mysql.Config {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = v.User, v.Password, v.Database
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(v.Host, strconv.Itoa(v.Port))
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 10*time.Second, 120*time.Second, 30*time.Second
	cfg.InterpolateParams = true
	return cfg
}

func (v *MySQLVector) connect(ctx context.Context, write bool) (*sql.Conn, error) {
	v.mu.Lock()
	if v.pool == nil {
		connector, err := mysql.NewConnector(v.config())
		if err != nil {
			v.mu.Unlock()
			return nil, domain.ErrVectorRoute
		}
		v.pool = sql.OpenDB(connector)
		v.pool.SetMaxOpenConns(8)
		v.pool.SetConnMaxIdleTime(5 * time.Minute)
	}
	db := v.pool
	v.mu.Unlock()
	conn, err := db.Conn(ctx)
	var code *mysql.MySQLError
	if write && errors.As(err, &code) && code.Number == 1049 {
		// mo-vector provisions the configured database on first use.
		cfg := v.config()
		cfg.DBName = ""
		connector, e := mysql.NewConnector(cfg)
		if e != nil {
			return nil, domain.ErrVectorRoute
		}
		init := sql.OpenDB(connector)
		defer init.Close()
		if _, e = init.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+v.Database+"`"); e != nil {
			return nil, vectorDBError(ctx, e)
		}
		conn, err = db.Conn(ctx)
	}
	return conn, vectorDBError(ctx, err)
}

func (v *MySQLVector) open(ctx context.Context, k domain.Index, write bool) (mysqlCollection, error) {
	if v.Backend != "matrixone" || k.Backend != v.Backend || k.Tenant == "" || k.Dataset == "" || v.Host == "" || v.Port < 1 || v.Port > 65535 || v.User == "" || v.Password == "" || !collectionName.MatchString(v.Database) || !collectionName.MatchString(k.Collection) {
		return mysqlCollection{}, domain.ErrVectorRoute
	}
	conn, err := v.connect(ctx, write)
	return mysqlCollection{Conn: conn, table: "`" + strings.ToLower(k.Collection) + "`", dataset: k.Dataset}, err
}

const mysqlDataset = "JSON_UNQUOTE(JSON_EXTRACT(meta,'$.dataset_id'))=?"
const mysqlDocument = "JSON_UNQUOTE(JSON_EXTRACT(meta,'$.document_id'))"

func (c mysqlCollection) ensure(ctx context.Context, dim int) error {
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

func mysqlIDs(args *[]any, ids []string) string {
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
		stmt := "DELETE FROM " + c.table + " WHERE " + mysqlDataset + " AND id IN " + mysqlIDs(&args, batch)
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
	defer c.Close()
	if err = c.ensure(ctx, len(points[0].Vector)); err != nil {
		return err
	}
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer tx.Rollback()
	// A colliding ID belonging to another dataset is left in place. Its
	// primary key rejects the insert and rolls back the entire replacement.
	if err = c.remove(ctx, tx, ids); err != nil {
		return err
	}
	for batch := range slices.Chunk(points, 64) {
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
		stmt := "INSERT INTO " + c.table + " (id,document,meta,embedding) VALUES " + strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(batch)), ",")
		if _, err = tx.ExecContext(ctx, stmt, args...); err != nil {
			return vectorDBError(ctx, err)
		}
	}
	return vectorDBError(ctx, tx.Commit())
}

func (v *MySQLVector) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return err
	}
	defer c.Close()
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer tx.Rollback()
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
	if q.Text == "" && len(q.Vector) == 0 {
		return nil, nil
	}
	c, err := v.open(ctx, k, false)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	// The pinned mo-vector client uses L2 even if MATRIXONE_METRIC was
	// configured. Full text uses boolean MATCH and the release's 1-rank score.
	expr, order := "MATCH(document) AGAINST(? IN BOOLEAN MODE)", ""
	arg := "+" + q.Text
	if len(q.Vector) != 0 {
		vec, err := json.Marshal(q.Vector)
		if err != nil {
			return nil, domain.ErrEmbedding
		}
		expr, order, arg = "l2_distance(embedding,?)", " ORDER BY distance ASC", string(vec)
	}
	args := []any{arg, c.dataset}
	stmt := "SELECT id,document,meta," + expr + " AS distance FROM " + c.table + " WHERE " + mysqlDataset
	if len(q.Documents) != 0 {
		stmt += " AND " + mysqlDocument + " IN " + mysqlIDs(&args, q.Documents)
	}
	stmt += order + " LIMIT ?"
	args = append(args, q.Limit)
	rows, err := c.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, vectorDBError(ctx, err)
	}
	defer rows.Close()
	var out []domain.Point
	for rows.Next() {
		var p domain.Point
		var id string
		var raw []byte
		var distance float64
		if err := rows.Scan(&id, &p.Content, &raw, &distance); err != nil {
			return nil, vectorDBError(ctx, err)
		}
		if json.Unmarshal(raw, &p.VectorMetadata) != nil || p.Node == "" || p.Document == "" || id != p.Node || p.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		p.Score = 1 - distance
		if len(q.Vector) > 0 {
			p.Score = 1 / (1 + distance)
		}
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
	defer c.Close()
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return vectorDBError(ctx, err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id,meta FROM "+c.table+" WHERE "+mysqlDataset, c.dataset)
	if err != nil {
		if len(nodes) == 0 && c.missingTable(err) {
			return nil
		}
		return vectorDBError(ctx, err)
	}
	defer rows.Close()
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
