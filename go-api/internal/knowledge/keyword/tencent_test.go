package keyword

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestTencentBM25(t *testing.T) {
	raw, err := os.ReadFile("testdata/tencent.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		Params json.RawMessage
		Stop   []string
		Cases  []struct {
			Text            string
			Document, Query [][2]float64
		}
	}
	if err = json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	lex, err := load()
	if err != nil {
		t.Fatal(err)
	}
	m := &TencentBM25{lex: lex, stop: map[string]bool{}}
	for _, s := range sample.Stop {
		m.stop[s] = true
	}
	if err = json.Unmarshal(sample.Params, &m.params); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("DIFY_TEST_TENCENT_MODEL"); dir != "" {
		if m, err = LoadTencentBM25(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range sample.Cases {
		for _, query := range []bool{false, true} {
			want := c.Document
			if query {
				want = c.Query
			}
			got := m.Encode(c.Text, query)
			if len(got) != len(want) {
				t.Errorf("%q query=%t: %d terms, want %d: %v", c.Text, query, len(got), len(want), got)
				continue
			}
			for i, term := range got {
				if float64(term.ID) != want[i][0] || math.IsNaN(term.Weight) || math.Abs(term.Weight-want[i][1]) > 1e-12 {
					t.Errorf("%q query=%t term %d: %v, want %v", c.Text, query, i, term, want[i])
					break
				}
			}
		}
	}
}

func TestTencentModelIntegrity(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadTencentBM25(dir); err == nil {
		t.Fatal("missing model accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "stopwords.txt"), []byte("incorrect version"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTencentBM25(dir); err == nil || err.Error() != "unexpected Tencent text model version" {
		t.Fatal(err)
	}
}
