package adapter

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func matrixOneTest(t *testing.T) (*MySQLVector, domain.Index, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	v := &MySQLVector{Backend: "matrixone", Host: "localhost", Port: 6001, Database: "db", User: "test", Password: "local", pool: db}
	t.Cleanup(func() {
		m.ExpectClose()
		v.Close()
		if err := m.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return v, domain.Index{Backend: v.Backend, Dataset: "own", Tenant: "tenant", Collection: "Shared"}, m
}

func TestMatrixOneScoring(t *testing.T) {
	v, k, m := matrixOneTest(t)
	const meta = `{"dataset_id":"own","doc_id":"node","document_id":"doc"}`
	for _, text := range []bool{false, true} {
		query := domain.VectorQuery{Limit: 3, Documents: []string{"doc"}, Threshold: .5, Vector: []float64{1, 0}}
		result := sqlmock.NewRows([]string{"id", "document", "meta", "distance"}).AddRow("other", "wrong", meta, 0).AddRow("node", "right", meta, .25).AddRow("node", "low", meta, 2)
		want := .8
		if text {
			query.Text, query.Vector = "Dify's text", nil
			m.ExpectQuery("SELECT .*MATCH.*AGAINST.*FROM .shared. WHERE .*dataset_id.* AND .*document_id.* IN .* LIMIT").WithArgs("+Dify's text", "own", "doc", 3).WillReturnRows(result)
			want = .75
		} else {
			m.ExpectQuery("SELECT .*l2_distance.*FROM .shared. WHERE .*dataset_id.* AND .*document_id.* IN .* ORDER BY distance ASC LIMIT").WithArgs("[1,0]", "own", "doc", 3).WillReturnRows(result)
		}
		rows, err := v.Search(t.Context(), k, query)
		if err != nil || len(rows) != 1 || rows[0].Content != "right" || rows[0].Score != want {
			t.Fatal(rows, err)
		}
	}
	k.Collection = "invalid/name"
	if err := v.Delete(t.Context(), k, []string{"node"}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}

func TestMatrixOneAtomicReplacement(t *testing.T) {
	v, k, m := matrixOneTest(t)
	ctx := t.Context()
	for _, statement := range []string{"SET experimental_ivf_index=1", "SET experimental_fulltext_index=1", "CREATE TABLE IF NOT EXISTS .shared. .*VECF64.*vector_l2_ops.*FULLTEXT.*PARSER json"} {
		m.ExpectExec(statement).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	m.ExpectBegin()
	m.ExpectExec("DELETE FROM .shared. WHERE .*dataset_id.* AND id IN").WithArgs("own", "node").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("INSERT INTO .shared. ").WithArgs("node", "a'b", sqlmock.AnyArg(), "[1,0]").WillReturnError(&mysql.MySQLError{Number: 1062, Message: "other row"})
	m.ExpectRollback()
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "node", Document: "doc", Dataset: k.Dataset}, Vector: []float64{1, 0}, Content: "a'b"}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err != domain.ErrVectorStore {
		t.Fatal(err)
	}
	m.ExpectBegin()
	m.ExpectQuery("SELECT id,meta FROM .shared. WHERE .*dataset_id").WithArgs("own").WillReturnRows(sqlmock.NewRows([]string{"id", "meta"}).AddRow("old", `{"doc_id":"old","dataset_id":"own","document_id":"doc"}`))
	m.ExpectRollback()
	if err := v.VerifyAndPrune(ctx, k, []string{"missing"}); err != domain.ErrVectorStore {
		t.Fatal(err)
	}
	m.ExpectBegin()
	m.ExpectQuery("SELECT id,meta").WithArgs("own").WillReturnError(&mysql.MySQLError{Number: 1064, Message: "invalid SQL"})
	m.ExpectRollback()
	if err := v.VerifyAndPrune(ctx, k, nil); err != domain.ErrVectorStore {
		t.Fatal(err)
	}
}

func TestTiDBVectorSQL(t *testing.T) {
	v, k, m := matrixOneTest(t)
	v.Backend, k.Backend = "tidb_vector", "tidb_vector"
	ctx := t.Context()
	meta := `{"doc_id":"node","dataset_id":"own","document_id":"doc"}`
	hits := func(score float64) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "text", "meta", "distance"}).AddRow("node", "Dify", meta, score)
	}
	q := domain.VectorQuery{Text: "paragraph", Limit: 5, Documents: []string{"doc"}, Threshold: .7}
	if rows, err := v.Search(ctx, k, q); err != nil || len(rows) > 0 {
		t.Fatal("disabled fulltext", rows, err)
	}
	q.Vector = []float64{1, 0}
	m.ExpectQuery("SELECT id,text,meta,VEC_COSINE_DISTANCE.*FROM .shared. WHERE .*dataset_id.*AND document_id IN .*ORDER BY distance ASC LIMIT").WithArgs("[1,0]", "own", "doc", 5).WillReturnRows(hits(.25))
	if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 1 || rows[0].Score != .75 {
		t.Fatal("cosine", rows, err)
	}
	v.FullText = true
	q.Vector = nil
	q.Text = "a'b"
	m.ExpectQuery(`SELECT id,text,meta,FTS_MATCH_WORD\(\?,text\).*FROM .shared. WHERE .*dataset_id.*AND FTS_MATCH_WORD\(\?,text\) AND document_id IN .* ORDER BY distance DESC LIMIT`).WithArgs(q.Text, "own", q.Text, "doc", 5).WillReturnRows(hits(1.25))
	if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 1 || rows[0].Score != 1.25 {
		t.Fatal("BM25", rows, err)
	}
	c, err := v.open(ctx, k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	for _, count := range []int{0, 1} {
		m.ExpectExec(`CREATE TABLE IF NOT EXISTS .shared. .*doc_id .*document_id .*VECTOR<FLOAT>\(2\).*VEC_COSINE_DISTANCE.*HNSW, FULLTEXT INDEX idx_text.*MULTILINGUAL`).WillReturnResult(sqlmock.NewResult(0, 0))
		m.ExpectQuery("SELECT COUNT.*FROM INFORMATION_SCHEMA.STATISTICS").WithArgs("shared", "idx_text").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(count))
		if count == 0 {
			m.ExpectExec("ALTER TABLE .shared. ADD FULLTEXT INDEX idx_text").WillReturnError(&mysql.MySQLError{Number: 1061})
		}
		if err := c.ensure(ctx, 2); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTiDBVectorInvalidCA(t *testing.T) {
	v := &MySQLVector{Backend: "tidb_vector", Host: "127.0.0.1", Port: 4000, Database: "test", User: "test", CAFile: t.TempDir() + "/missing.pem"}
	defer v.Close()
	k := domain.Index{Backend: "tidb_vector", Tenant: "tenant", Dataset: "own", Collection: "valid"}
	if _, err := v.Search(t.Context(), k, domain.VectorQuery{Limit: 1, Vector: []float64{1}}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}
