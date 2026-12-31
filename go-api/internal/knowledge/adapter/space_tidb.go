package adapter

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type spaceTiDB struct {
	db   *sql.DB
	conn *sql.Conn
}

// TiFlash belongs to the tenant's external cluster. Pin one verified TLS
// connection for the entire request, including all packed search windows.
func NewSpaceTiDB(ctx context.Context, b domain.TiDBBinding, host string, port int) (domain.SpaceIndexClient, error) {
	if b.ClusterID == "" || b.Account == "" || b.Password == "" || host == "" || port < 1 || port > 65535 {
		return nil, domain.ErrVectorRoute
	}
	timeout := 120 * time.Second
	if until, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(until))
	}
	if timeout <= 0 {
		return nil, context.DeadlineExceeded
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd = b.Account, b.Password
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(host, strconv.Itoa(port))
	cfg.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = min(10*time.Second, timeout), timeout, min(30*time.Second, timeout)
	cfg.InterpolateParams = true
	if err := cfg.Apply(mysql.Charset("utf8mb4", "")); err != nil {
		return nil, domain.ErrVectorRoute
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, domain.ErrVectorRoute
	}
	db := sql.OpenDB(connector)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, domain.ErrVectorStore
	}
	return &spaceTiDB{db: db, conn: conn}, nil
}

func (c *spaceTiDB) Close() error { return errors.Join(c.conn.Close(), c.db.Close()) }

func tidbTimeHint(ctx context.Context) string {
	if until, ok := ctx.Deadline(); ok {
		return fmt.Sprintf("MAX_EXECUTION_TIME(%d)", max(1, (time.Until(until)-time.Second).Milliseconds()))
	}
	return ""
}
func tidbSelect(ctx context.Context) string {
	if hint := tidbTimeHint(ctx); hint != "" {
		return "SELECT /*+ " + hint + " */ "
	}
	return "SELECT "
}

func (c *spaceTiDB) ensure(ctx context.Context, name, op string) (bool, error) {
	if op == "upsert" {
		if _, err := c.conn.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `ai`"); err != nil {
			return false, err
		}
	}
	var table string
	err := c.conn.QueryRowContext(ctx, tidbSelect(ctx)+"TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_NAME=?", "ai", name).Scan(&table)
	missing := errors.Is(err, sql.ErrNoRows)
	if missing && op != "upsert" {
		return false, nil
	}
	if !missing && err != nil {
		return false, err
	}
	if _, err = c.conn.ExecContext(ctx, "USE `ai`"); err != nil {
		return false, err
	}
	if missing {
		if _, err = c.conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS `"+name+"` (id CHAR(36) PRIMARY KEY, generation_id CHAR(36) NOT NULL, content_hash CHAR(64) NOT NULL, text MEDIUMTEXT NOT NULL)"); err != nil {
			return false, err
		}
	}
	if op == "upsert" {
		rows, err := c.conn.QueryContext(ctx, "SHOW INDEX FROM `"+name+"` WHERE Key_name='text_fts'")
		if err != nil {
			return false, err
		}
		exists := rows.Next()
		if err = errors.Join(rows.Close(), rows.Err()); err != nil {
			return false, err
		}
		if !exists {
			_, err = c.conn.ExecContext(ctx, "ALTER TABLE `"+name+"` ADD FULLTEXT INDEX text_fts (text) WITH PARSER MULTILINGUAL ADD_COLUMNAR_REPLICA_ON_DEMAND")
			var code *mysql.MySQLError
			if err != nil && (!errors.As(err, &code) || code.Number != 1061) {
				return false, err
			}
		}
	}
	if op == "upsert" || op == "search" {
		var available sql.NullInt64
		err = c.conn.QueryRowContext(ctx, tidbSelect(ctx)+"AVAILABLE FROM information_schema.TIFLASH_REPLICA WHERE TABLE_SCHEMA=? AND TABLE_NAME=?", "ai", name).Scan(&available)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (!available.Valid || available.Int64 != 1) {
			return false, domain.ErrVectorPending
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *spaceTiDB) Execute(ctx context.Context, name string, r domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
	// SQL identifiers cannot be parameters. Accept only the server-derived hex name.
	if !r.Scope.Text() || name != r.Scope.Collections(false)[0] {
		return nil, domain.ErrVectorRoute
	}
	exists, err := c.ensure(ctx, name, r.Operation)
	if err != nil || !exists {
		return nil, err
	}
	out := &domain.SpaceIndexResult{}
	if r.Operation == "upsert" {
		var args []any
		for _, p := range r.Points {
			args = append(args, p.ID, p.Generation, p.Hash, p.Text)
		}
		values := strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(r.Points)), ",")
		_, err = c.conn.ExecContext(ctx, "INSERT INTO `"+name+"` (id,generation_id,content_hash,text) VALUES "+values+" ON DUPLICATE KEY UPDATE id=id", args...)
		return out, err
	}
	if len(r.IDs) == 0 || len(r.IDs) > domain.SpaceWindow {
		return nil, domain.ErrSpaceIndex
	}
	ids := make([]any, len(r.IDs))
	for i, id := range r.IDs {
		ids[i] = id
	}
	selector := "id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
	switch r.Operation {
	case "search":
		args := append([]any{r.Query, r.Query}, ids...)
		stmt := "SELECT /*+ READ_FROM_STORAGE(TIFLASH[" + name + "]) " + tidbTimeHint(ctx) + " */ id, fts_match_word(?,text) AS score FROM `" + name + "` IGNORE INDEX (PRIMARY) WHERE fts_match_word(?,text) AND " + selector
		if !r.Scope.Raw() {
			words := strings.Fields(r.Query)
			slices.Sort(words)
			words = slices.Compact(words)
			escape := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
			stmt += strings.Repeat(" AND CONCAT(' ',text,' ') LIKE ? ESCAPE '!'", len(words))
			for _, w := range words {
				args = append(args, "% "+escape.Replace(w)+" %")
			}
		}
		rows, err := c.conn.QueryContext(ctx, stmt+" ORDER BY score DESC, id LIMIT ?", append(args, r.Limit)...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			var score float64
			if err = rows.Scan(&id, &score); err != nil {
				return nil, err
			}
			out.Matches = append(out.Matches, domain.SpaceMatch{ID: id, Score: &score})
		}
		return out, rows.Err()
	case "delete":
		if _, err = c.conn.ExecContext(ctx, "DELETE FROM `"+name+"` WHERE "+selector, ids...); err != nil {
			return nil, err
		}
	case "get":
	default:
		return nil, domain.ErrSpaceIndex
	}
	rows, err := c.conn.QueryContext(ctx, "SELECT id,generation_id,content_hash,text FROM `"+name+"` WHERE "+selector, ids...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if r.Operation == "delete" {
			return nil, domain.ErrVectorStore
		}
		var p domain.SpacePoint
		if err = rows.Scan(&p.ID, &p.Generation, &p.Hash, &p.Text); err != nil {
			return nil, err
		}
		out.Points = append(out.Points, p)
	}
	return out, rows.Err()
}
