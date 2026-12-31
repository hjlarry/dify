package adapter

import (
	"errors"
	"math"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestIRISRoute(t *testing.T) {
	v := &IRIS{Host: "localhost", Port: 1972, User: "test", Password: "test+@%#/", Namespace: "USER", Schema: "dify", TextIndex: true, Language: "en", MinConnections: 1, MaxConnections: 3}
	defer v.Close()
	k := domain.Index{Tenant: "tenant", Dataset: "dataset", Backend: "iris", Collection: "Vector_index_01_Node"}
	c, err := v.open(k)
	if err != nil || c.table() != "dify.EMBEDDING_VECTOR_INDEX_01_NODE" || c.textName() != "idx_EMBEDDING_VECTOR_INDEX_01_NODE_text" || c.rank() != "dify.EMBEDDINGVECTORINDEX01NODE_idxEMBEDDINGVECTORINDEX01NODEtextRank" || c.db.Stats().MaxOpenConnections != 3 {
		t.Fatal(c, err)
	}
	if _, err = v.Search(t.Context(), k, domain.VectorQuery{Vector: []float64{math.NaN()}, Limit: 1}); !errors.Is(err, domain.ErrEmbedding) {
		t.Fatal(err)
	}
	if hits, err := v.Search(t.Context(), k, domain.VectorQuery{Limit: 1}); err != nil || len(hits) > 0 {
		t.Fatal(hits, err)
	}
	for _, name := range []string{"", "schema.table", "table WHERE", "abc-123", "中文"} {
		bad := k
		bad.Collection = name
		if _, err = v.open(bad); !errors.Is(err, domain.ErrVectorRoute) {
			t.Fatal(name, err)
		}
	}
	v.Language = "en'"
	if _, err = v.open(k); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	v.Language = "zh"
	v.MinConnections = 4
	if _, err = v.open(k); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}

func TestIRISPartialPageCloseError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	v := &IRIS{db: db, Host: "local", User: "test", Password: "test", Port: 1972, Schema: "dify", Namespace: "USER", MinConnections: 1, MaxConnections: 1}
	defer v.Close()
	k := domain.Index{Tenant: "tenant", Dataset: "dataset", Backend: "iris", Collection: "Legacy"}
	for _, fail := range []bool{false, true} {
		rows := sqlmock.NewRows([]string{"id", "text", "meta", "score"})
		for _, id := range []string{"one", "two"} {
			rows.AddRow(id, "body", []byte(`{"doc_id":"`+id+`","dataset_id":"dataset","document_id":"doc"}`), .9)
		}
		if fail {
			rows.CloseError(errors.New("could not finish page"))
		}
		mock.ExpectQuery("SELECT id,text,meta,VECTOR_COSINE").WillReturnRows(rows).RowsWillBeClosed()
		got, err := v.Search(t.Context(), k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1})
		if fail {
			if !errors.Is(err, domain.ErrVectorStore) || len(got) != 0 {
				t.Fatal("partial success", got, err)
			}
		} else if err != nil || len(got) != 1 || got[0].Node != "one" {
			t.Fatal(got, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
