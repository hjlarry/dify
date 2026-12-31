package adapter

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestOceanBaseSearch(t *testing.T) {
	v, k, m := matrixOneTest(t)
	v.Backend, k.Backend = "oceanbase", "seekdb"
	ctx := t.Context()
	q := domain.VectorQuery{Limit: 5, Documents: []string{"doc"}, Text: "needle ' ?"}
	if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	v.FullText = true
	version := func(comment string) {
		m.ExpectQuery("SELECT @@version_comment").WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(comment))
	}
	for _, comment := range []string{"OceanBase 4.3.5.0 CE", "OceanBase 4.2.5.2", "unknown"} {
		version(comment)
		if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 0 {
			t.Fatal(comment, rows, err)
		}
	}
	const meta = `{"dataset_id":"own","doc_id":"node","document_id":"doc"}`
	result := func(n float64) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "text", "metadata", "distance"}).AddRow("node", "body", meta, n)
	}
	for _, comment := range []string{"OceanBase 4.3.5.1", "OceanBase 4.3.5.3 seekdb (r1.4.0.0)", "OceanBase 4.4.0.0 CE"} {
		version(comment)
		m.ExpectQuery(`SELECT id,text,metadata,MATCH.*FROM .shared. WHERE .*metadata.*dataset_id.*AND MATCH.* > 0 AND .*document_id.* ORDER BY distance DESC LIMIT`).WithArgs(q.Text, "own", q.Text, "doc", 5).WillReturnRows(result(1.42))
		if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 1 || rows[0].Score != 1.42 {
			t.Fatal(comment, rows, err)
		}
	}
	q.Vector = []float64{1, 0}
	v.OceanBase.EFSearch = 72
	for _, tc := range []struct {
		metric, expression string
		raw, score         float64
	}{{"", "l2_distance", 1, .5}, {"cosine", "cosine_distance", .25, .75}, {"inner_product", "inner_product", .6, -.6}} {
		v.Metric = tc.metric
		q.Threshold = tc.score
		m.ExpectExec("SET @@ob_hnsw_ef_search =").WithArgs(72).WillReturnResult(sqlmock.NewResult(0, 0))
		m.ExpectQuery("SELECT id,text,metadata,"+tc.expression+".*WHERE .*dataset_id.*AND .*document_id.* ORDER BY distance ASC APPROXIMATE LIMIT").WithArgs("[1,0]", "own", "doc", 5).WillReturnRows(result(tc.raw))
		if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 1 || rows[0].Score != tc.score {
			t.Fatal(tc.metric, rows, err)
		}
	}
}

func TestOceanBaseIndexOptions(t *testing.T) {
	v, k, m := matrixOneTest(t)
	v.Backend, k.Backend = "oceanbase", "oceanbase"
	ctx := t.Context()
	v.FullText = true
	v.OceanBase.Parser = "unknown"
	if _, err := v.open(ctx, k, true); err != domain.ErrVectorRoute {
		t.Fatal(err)
	}
	v.OceanBase.Parser = "ngram"
	v.Metric = "custom"
	if _, err := v.open(ctx, k, true); err != domain.ErrVectorRoute {
		t.Fatal(err)
	}
	v.HNSWM, v.OceanBase.EFConstruction, v.Metric = 12, 90, "cosine"
	c, err := v.open(ctx, k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	m.ExpectQuery("SELECT @@version_comment").WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow("OceanBase 4.3.5.3"))
	m.ExpectExec("CREATE TABLE IF NOT EXISTS .shared. .*metadata JSON.*DISTANCE=cosine,M=12,EF_CONSTRUCTION=90,TYPE=HNSW.*idx_metadata_doc_id.*FULLTEXT.*PARSER ngram").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectQuery("SELECT COUNT.*INFORMATION_SCHEMA.STATISTICS").WithArgs("shared", "fulltext_index_for_col_text").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	m.ExpectExec("ALTER TABLE .shared. ADD FULLTEXT INDEX fulltext_index_for_col_text .*WITH PARSER ngram").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := c.ensure(ctx, 2); err != nil {
		t.Fatal(err)
	}
}
