package keyword

import "math"

// Similarity computes cosine similarity scores with the same document-set
// IDF as WeightRerank. Extract returns distinct Jieba keywords, so each
// term's frequency within a document is one. Query-only terms weigh zero.
func Similarity(query string, documents []string) ([]float64, error) {
	terms, err := Extract(query, 10)
	if err != nil {
		return nil, err
	}
	words := make([][]string, len(documents))
	counts := map[string]int{}
	for i, text := range documents {
		words[i], err = Extract(text, 10)
		if err != nil {
			return nil, err
		}
		for _, term := range words[i] {
			counts[term]++
		}
	}
	square := map[string]float64{}
	for term, n := range counts {
		w := math.Log(float64(1+len(documents))/float64(1+n)) + 1
		square[term] = w * w
	}
	q := map[string]float64{}
	var norm float64
	for _, term := range terms {
		q[term] = square[term]
		norm += square[term]
	}
	scores := make([]float64, len(documents))
	for i, doc := range words {
		var dot, size float64
		for _, term := range doc {
			dot += q[term]
			size += square[term]
		}
		if size > 0 && norm > 0 {
			scores[i] = dot / (math.Sqrt(size) * math.Sqrt(norm))
		}
	}
	return scores, nil
}
