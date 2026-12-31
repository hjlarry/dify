package adapter

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestHologresSDKIndexProperties(t *testing.T) {
	k := domain.Index{Tenant: "tenant", Dataset: "ds", Collection: "LegacyCollection", Backend: "hologres"}
	v := &Hologres{Tokenizer: "jieba", Distance: "Cosine", Quantization: "rabitq", MaxDegree: 64, EFConstruction: 400}
	ddl := v.ddl(k, `"embedding_legacycollection"`, 768)
	if len(ddl) != 3 || !strings.Contains(ddl[0], "id TEXT PRIMARY KEY") || !strings.Contains(ddl[0], "array_length(embedding,1)=768") || ddl[2] != `CREATE INDEX IF NOT EXISTS "ft_idx_LegacyCollection" ON "embedding_legacycollection" USING FULLTEXT (text) WITH (tokenizer = 'jieba')` {
		t.Fatal(ddl)
	}
	var props struct {
		Embedding struct {
			Algorithm string
			Distance  string `json:"distance_method"`
			Builder   struct {
				Reorder      bool   `json:"use_reorder"`
				Quantization string `json:"base_quantization_type"`
				Degree       int    `json:"max_degree"`
				EF           int    `json:"ef_construction"`
			} `json:"builder_params"`
		}
	}
	for _, tc := range []struct {
		distance, fn, quant string
		reorder             bool
	}{{"Cosine", "approx_cosine_distance", "rabitq", true}, {"Euclidean", "approx_euclidean_distance", "fp16", false}, {"InnerProduct", "approx_inner_product_distance", "sq8", false}} {
		v.Distance, v.Quantization = tc.distance, tc.quant
		ddl = v.ddl(k, `"embedding_legacycollection"`, 768)
		spec := strings.TrimSuffix(strings.TrimPrefix(ddl[1], "CALL set_table_property('embedding_legacycollection','vectors','"), "')")
		if err := json.Unmarshal([]byte(spec), &props); err != nil {
			t.Fatal(err, spec)
		}
		e, b := props.Embedding, props.Embedding.Builder
		if e.Algorithm != "HGraph" || e.Distance != tc.distance || b.Quantization != tc.quant || b.Reorder != tc.reorder || b.Degree != 64 || b.EF != 400 || v.distanceFunction() != tc.fn {
			t.Fatal(tc, spec)
		}
	}
	if vec, err := pgArrayVector([]float64{1, .3, -.5}); err != nil || vec != "{1,0.3,-0.5}" {
		t.Fatal(vec, err)
	}
	for _, vec := range [][]float64{nil, {math.Inf(1)}} {
		if _, err := pgArrayVector(vec); err != domain.ErrEmbedding {
			t.Fatal(err)
		}
	}
}

func TestHologresInvalidSettings(t *testing.T) {
	k := domain.Index{Tenant: "tenant", Dataset: "ds", Collection: "existing", Backend: "hologres"}
	for _, s := range []string{"tokenizer", "schema", "quantization", "distance", "collection"} {
		v := &Hologres{VectorDatabase: VectorDatabase{Host: "localhost", User: "local", Password: "local", Database: "test", Schema: "public", Port: 5432, Min: 1, Max: 1}, Tokenizer: "jieba", Distance: "Cosine", Quantization: "rabitq", MaxDegree: 64, EFConstruction: 400}
		key := k
		const invalid = "unknown'"
		switch s {
		case "tokenizer":
			v.Tokenizer = invalid
		case "schema":
			v.Schema = invalid
		case "quantization":
			v.Quantization = invalid
		case "distance":
			v.Distance = invalid
		case "collection":
			key.Collection = invalid
		}
		db, _, err := v.open(t.Context(), key)
		v.Close()
		if err != domain.ErrVectorRoute || db != nil {
			t.Fatal(s, err)
		}
	}
}
