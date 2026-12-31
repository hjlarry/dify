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
