package adapter

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type OceanBaseOptions struct {
	Parser                                     string
	BatchSize, PoolSize, MaxOverflow           int
	EFConstruction, EFSearch, RefreshThreshold int
}

func (c *mysqlCollection) configureOceanBase(o OceanBaseOptions) error {
	c.metric = cmp.Or(c.metric, "l2")
	switch c.metric {
	case "l2", "cosine", "inner_product":
	default:
		return domain.ErrVectorRoute
	}
	o.Parser = cmp.Or(o.Parser, "ik")
	if c.fullText {
		switch o.Parser {
		case "ngram", "beng", "space", "ngram2", "ik", "japanese_ftparser", "thai_ftparser":
		default:
			return domain.ErrVectorRoute
		}
	}
	c.hnswM = cmp.Or(c.hnswM, 16)
	o.EFConstruction = cmp.Or(o.EFConstruction, 256)
	c.batch = cmp.Or(o.BatchSize, 100)
	if c.hnswM < 1 || o.EFConstruction < 1 || c.batch < 1 || o.PoolSize < 0 || o.MaxOverflow < -1 || o.EFSearch < -1 {
		return domain.ErrVectorRoute
	}
	c.ocean = o
	return nil
}

// SeekDB exposes an OceanBase-compatible version in the second field.
// Older servers cannot combine vector and full-text indexes in one table.
func (c mysqlCollection) hybridOceanBase(ctx context.Context) (bool, error) {
	if !c.fullText {
		return false, nil
	}
	var comment string
	if err := c.QueryRowContext(ctx, "SELECT @@version_comment").Scan(&comment); err != nil {
		return false, vectorDBError(ctx, err)
	}
	fields := strings.Fields(comment)
	var version [4]int
	if len(fields) < 2 {
		return false, nil
	}
	if n, _ := fmt.Sscanf(fields[1], "%d.%d.%d.%d", &version[0], &version[1], &version[2], &version[3]); n < 2 {
		return false, nil
	}
	return slices.Compare(version[:], []int{4, 3, 5, 1}) >= 0, nil
}

func (c mysqlCollection) ensureOceanBase(ctx context.Context, dim int) error {
	hybrid, err := c.hybridOceanBase(ctx)
	if err != nil {
		return err
	}
	fulltext := "FULLTEXT INDEX fulltext_index_for_col_text (text) WITH PARSER " + c.ocean.Parser
	ft := ""
	if hybrid {
		ft = ", " + fulltext
	}
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
 id VARCHAR(36) PRIMARY KEY, vector VECTOR(%d), text LONGTEXT, metadata JSON,
 VECTOR INDEX vector_index (vector) WITH (DISTANCE=%s,M=%d,EF_CONSTRUCTION=%d,TYPE=HNSW),
 INDEX idx_metadata_doc_id ((CAST(metadata->>'$.document_id' AS CHAR(64))))%s
 )`, c.table, dim, c.metric, c.hnswM, c.ocean.EFConstruction, ft)
	if _, err := c.ExecContext(ctx, ddl); err != nil {
		return vectorDBError(ctx, err)
	}
	if hybrid {
		return c.ensureIndex(ctx, "fulltext_index_for_col_text", fulltext)
	}
	return nil
}
