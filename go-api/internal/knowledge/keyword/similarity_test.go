package keyword_test

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"math"
	"testing"
)

func TestWeightedKeywords(t *testing.T) {
	// Dify 1.21.1 WeightRerankRunner._calculate_keyword_score with Jieba 0.42.1.
	docs := []string{"Dify 编排工作流 workflow", "workflow", "workflow workflow 数据库", "Dify", "Apple banana", ""}
	for query, want := range map[string][]float64{
		"Dify workflow": {.6045046342591623, .6451024322949591, .3672004378146774, .764096101185661, 0, 0},
		"工作流 数据库":       {.3983008119371578, 0, .5813763871489306, 0, 0, 0},
		"workflow":      {.38996740989416023, 1, .5692126078464124, 0, 0, 0},
		"x":             {0, 0, 0, 0, 0, 0},
	} {
		got, err := keyword.Similarity(query, docs)
		if err != nil || len(got) != len(want) {
			t.Fatal(got, err)
		}
		for i, n := range want {
			if math.Abs(got[i]-n) > 1e-12 {
				t.Fatal(query, got, want)
			}
		}
	}
}
