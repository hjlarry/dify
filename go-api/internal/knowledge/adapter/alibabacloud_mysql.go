package adapter

import (
	"context"
	"crypto/md5"
	"fmt"
	"strings"
)

func (c mysqlCollection) ensureAlibabaCloud(ctx context.Context, dim int) error {
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
 id VARCHAR(36) PRIMARY KEY, text LONGTEXT NOT NULL, meta JSON NOT NULL,
 embedding VECTOR(%d) NOT NULL, VECTOR INDEX (embedding) M=%d DISTANCE=%s
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`, c.table, dim, c.hnswM, c.metric)
	if _, err := c.ExecContext(ctx, ddl); err != nil {
		return vectorDBError(ctx, err)
	}
	return c.ensureAlibabaIndexes(ctx)
}

func (c mysqlCollection) ensureAlibabaIndexes(ctx context.Context) error {
	// The release derives both index names from the lowercase, unquoted table.
	sum := md5.Sum([]byte(strings.Trim(c.table, "\x60")))
	prefix := fmt.Sprintf("idx_%x_", sum[:4])
	meta, full := prefix+"meta", prefix+"text"
	if err := c.ensureIndex(ctx, meta, "INDEX "+meta+" ((CAST(JSON_UNQUOTE(JSON_EXTRACT(meta, '$.document_id')) AS CHAR(36))))"); err != nil {
		return err
	}
	return c.ensureIndex(ctx, full, "FULLTEXT INDEX "+full+" (text) WITH PARSER ngram")
}
