package adapter

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"strings"
	"testing"
)

func TestGaussIndexes(t *testing.T) {
	v := &PGVector{Backend: "opengauss"}
	k := domain.Index{Backend: v.Backend, Tenant: "local", Dataset: "d", Collection: "LegacyCollection"}
	const table = "embedding_legacycollection"
	ddl := v.gaussIndexes(k, table, 2000)
	if len(ddl) != 1 || !strings.Contains(ddl[0], "embedding_cosine_embedding_legacycollection_idx") || !strings.Contains(ddl[0], "USING hnsw (embedding vector_cosine_ops)") || strings.Contains(ddl[0], "enable_pq") {
		t.Fatal(ddl)
	}
	v.EnablePQ = true
	ddl = v.gaussIndexes(k, table, 384)
	if len(ddl) != 1 || !strings.Contains(ddl[0], "embedding_embedding_legacycollection_pq_idx") || !strings.Contains(ddl[0], "enable_pq=on,pq_m=96") {
		t.Fatal(ddl)
	}
	if ddl = v.gaussIndexes(k, table, 2001); len(ddl) > 0 {
		t.Fatal(ddl)
	}
	k.Backend = "vastbase"
	if _, _, err := v.open(t.Context(), k); err != domain.ErrVectorRoute {
		t.Fatal(err)
	}
	v.Backend = k.Backend
	ddl = v.gaussIndexes(k, table, 16384)
	if len(ddl) != 2 || !strings.Contains(ddl[0], "embedding_cosine_idx_0a31747a") || !strings.Contains(ddl[0], "USING graph_index (embedding floatvector_cosine_ops)") || !strings.Contains(ddl[1], "embedding_fulltext_idx_0a31747a") || !strings.Contains(ddl[1], "USING fulltext (text)") {
		t.Fatal(ddl)
	}
	if big := v.gaussIndexes(k, table, 16385); len(big) != 1 || big[0] != ddl[1] {
		t.Fatal(big)
	}
}

func TestGaussSearchDialect(t *testing.T) {
	for _, tc := range []struct{ backend, typ, condition, order string }{
		{"opengauss", "vector", "to_tsvector(text) @@ plainto_tsquery($1)", "ORDER BY score DESC LIMIT $4"},
		{"vastbase", "floatvector", "text @~@ $1", "ORDER BY score DESC NULLS LAST LIMIT $4"},
	} {
		v := &PGVector{Backend: tc.backend}
		k := domain.Index{Backend: tc.backend, Tenant: "tenant", Dataset: "ds", Collection: "LegacyCollection"}
		const table = "embedding_legacycollection"
		q := domain.VectorQuery{Documents: []string{"private"}, Text: "中文 ' search", Limit: 10}
		sql, arg, err := v.searchStatement(k.Backend, table, q)
		if err != nil || arg != q.Text || strings.Contains(sql, q.Text) || !strings.Contains(sql, tc.condition) || !strings.Contains(sql, tc.order) || !strings.Contains(sql, "meta->>'dataset_id'=$2") || !strings.Contains(sql, "meta->>'document_id'=ANY($3::text[])") {
			t.Fatal(sql, arg, err)
		}
		if k.Backend == "vastbase" && !strings.Contains(sql, "bm25_score() AS score") {
			t.Fatal(sql)
		}
		q.Vector = []float64{1, 0}
		sql, arg, err = v.searchStatement(k.Backend, table, q)
		if err != nil || arg != "[1,0]" || !strings.Contains(sql, "ORDER BY embedding <=> $1::text::"+tc.typ+" LIMIT $4") {
			t.Fatal(sql, arg, err)
		}
		q.Documents = []string{}
		if rows, err := v.Search(t.Context(), k, q); len(rows) != 0 || err != nil {
			t.Fatal(rows, err)
		}
	}
}
