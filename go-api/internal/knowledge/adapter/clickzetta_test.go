package adapter

import (
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/clickzetta"
	"strings"
	"testing"
)

func clickFixture(t *testing.T) (*ClickZetta, domain.Index, sqlmock.Sqlmock) {
	t.Helper()
	db, m, e := sqlmock.New()
	if e != nil {
		t.Fatal(e)
	}
	v := &ClickZetta{db: db, Config: clickzetta.Config{Schema: "lab"}, Metric: "cosine_distance", BatchSize: 100, Inverted: true, Analyzer: "chinese", Mode: "smart"}
	t.Cleanup(func() {
		if e := m.ExpectationsWereMet(); e != nil {
			t.Error(e)
		}
		v.Close()
	})
	return v, domain.Index{Tenant: "tenant", Dataset: "own", Collection: "Old-Collection", Backend: "clickzetta"}, m
}
func TestClickZettaCosineAndText(t *testing.T) {
	v, k, m := clickFixture(t)
	const meta = `{"dataset_id":"own","document_id":"doc","doc_id":"node"}`
	for _, text := range []bool{false, true} {
		m.ExpectQuery("DESC lab.old_collection").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("id"))
		rows := sqlmock.NewRows([]string{"id", "page_content", "metadata", "distance"}).AddRow("node", "content", meta, .4)
		q := domain.VectorQuery{Vector: []float64{1, 0}, Threshold: .8, Limit: 3, Documents: []string{"doc"}}
		score := .8
		if !text {
			m.ExpectQuery("SELECT .*COSINE_DISTANCE.*FROM lab.old_collection WHERE .*dataset_id.*document_id.*COSINE_DISTANCE.*ORDER BY distance LIMIT 3").WithArgs("[1,0]", "own", "doc", "[1,0]", 1.2).WillReturnRows(rows)
		} else {
			q.Vector = nil
			q.Text = "20%_off"
			score = 1
			m.ExpectQuery("SELECT .*MATCH_ALL").WithArgs("own", "doc", q.Text).WillReturnError(errors.New("no text index"))
			m.ExpectQuery("SELECT .*page_content LIKE .*ESCAPE").WithArgs("own", "doc", `%20\%\_off%`).WillReturnRows(rows)
		}
		got, e := v.Search(t.Context(), k, q)
		if e != nil || len(got) != 1 || got[0].Score != score {
			t.Fatal(got, e)
		}
	}
}

func TestClickZettaFailedInventory(t *testing.T) {
	v, k, m := clickFixture(t)
	for _, rows := range []*sqlmock.Rows{
		sqlmock.NewRows([]string{"id", "doc_id"}).AddRow("stale", "stale"),
		sqlmock.NewRows([]string{"id", "doc_id"}).AddRow("node", "node").AddRow("node", "node"),
		sqlmock.NewRows([]string{"id", "doc_id"}).AddRow("node", "wrong"),
		sqlmock.NewRows([]string{"id", "doc_id"}).AddRow("node", "node").AddRow("stale", "stale").RowError(1, errors.New("secret")),
	} {
		m.ExpectQuery("SELECT id, json_extract_string.*FROM lab.old_collection WHERE .*dataset_id").WithArgs("own").WillReturnRows(rows)
		if err := v.VerifyAndPrune(t.Context(), k, []string{"node"}); !errors.Is(err, domain.ErrVectorStore) {
			t.Fatal(err)
		}
	}
	m.ExpectQuery("DESC lab.old_collection").WillReturnError(errors.New("permission denied secret"))
	if err := v.Delete(t.Context(), k, []string{"node"}); !errors.Is(err, domain.ErrVectorStore) || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}
