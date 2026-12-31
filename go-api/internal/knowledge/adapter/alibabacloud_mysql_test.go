package adapter

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestAlibabaMySQLIndexLayout(t *testing.T) {
	v, k, m := matrixOneTest(t)
	ctx := t.Context()
	v.Backend, k.Backend = "alibabacloud_mysql", "alibabacloud_mysql"
	v.Metric = "not_a_distance"
	if _, err := v.open(ctx, k, true); err != domain.ErrVectorRoute {
		t.Fatal(err)
	}
	v.Metric = ""
	v.Charset = "utf8mb4;"
	if _, err := v.connector("db"); err != domain.ErrVectorRoute {
		t.Fatal(err)
	}
	v.Charset = "utf8mb4"
	if _, err := v.connector("db"); err != nil {
		t.Fatal(err)
	}
	m.ExpectExec(`CREATE TABLE IF NOT EXISTS .shared. .*embedding VECTOR\(2\) NOT NULL, VECTOR INDEX \(embedding\) M=6 DISTANCE=cosine.*ENGINE=InnoDB`).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, kind := range []string{"meta", "text"} {
		m.ExpectQuery("SELECT COUNT.*FROM INFORMATION_SCHEMA.STATISTICS").WithArgs("shared", "idx_9e81e7b9_"+kind).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		if kind == "meta" {
			m.ExpectExec(`ALTER TABLE .shared. ADD INDEX idx_9e81e7b9_meta .*JSON_UNQUOTE.*JSON_EXTRACT.*document_id.*CHAR\(36\)`).WillReturnResult(sqlmock.NewResult(0, 0))
		} else {
			m.ExpectExec(`ALTER TABLE .shared. ADD FULLTEXT INDEX idx_9e81e7b9_text \(text\) WITH PARSER ngram`).WillReturnResult(sqlmock.NewResult(0, 0))
		}
	}
	m.ExpectBegin()
	m.ExpectExec("DELETE FROM .shared. WHERE .*dataset_id.* AND id IN").WithArgs("own", "node").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec(`INSERT INTO .shared. \(id,text,meta,embedding\) VALUES \(\?,\?,\?,VEC_FromText\(\?\)\)`).WithArgs("node", "正文", sqlmock.AnyArg(), "[1,0]").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "node", Document: "doc", Dataset: k.Dataset}, Content: "正文", Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
}

func TestAlibabaMySQLSearch(t *testing.T) {
	v, k, m := matrixOneTest(t)
	v.Backend, k.Backend = "alibabacloud_mysql", "alibabacloud_mysql"
	const meta = `{"dataset_id":"own","doc_id":"node","document_id":"doc"}`
	results := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "text", "meta", "distance"}).AddRow("node", "正文", meta, nil).AddRow("node", "正文", meta, .5)
	}
	q := domain.VectorQuery{Limit: 4, Text: "文本 ' ?", Documents: []string{"doc"}}
	check := func(score float64) {
		t.Helper()
		rows, err := v.Search(t.Context(), k, q)
		if err != nil || len(rows) != 1 || rows[0].Score != score {
			t.Fatal(rows, err)
		}
	}
	m.ExpectQuery("SELECT id,text,meta,MATCH.*NATURAL LANGUAGE MODE.*WHERE .*dataset_id.*AND MATCH.*NATURAL LANGUAGE MODE.*document_id.*ORDER BY distance DESC LIMIT").WithArgs(q.Text, "own", q.Text, "doc", 4).WillReturnRows(results())
	check(.5)
	q.Vector = []float64{0, 1}
	for _, tc := range []struct {
		metric, fn string
		score      float64
	}{{"cosine", "VEC_DISTANCE_COSINE", .5}, {"euclidean", "VEC_DISTANCE_EUCLIDEAN", 2. / 3}} {
		v.Metric = tc.metric
		m.ExpectQuery(`SELECT id,text,meta,`+tc.fn+`\(embedding,VEC_FromText\(\?\)\).*WHERE .*dataset_id.*document_id.*ORDER BY distance ASC LIMIT`).WithArgs("[0,1]", "own", "doc", 4).WillReturnRows(results())
		check(tc.score)
	}
}
