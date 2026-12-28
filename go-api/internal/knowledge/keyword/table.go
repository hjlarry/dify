package keyword

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
)

var ErrFormat = errors.New("invalid stored keyword table")

type Table map[string][]string
type envelope struct {
	Type string `json:"__type__"`
	Data struct {
		ID      string `json:"index_id"`
		Summary any    `json:"summary"`
		Table   Table  `json:"table"`
	} `json:"__data__"`
}

func ObjectKey(tenant, dataset string) string {
	return "keyword_files/" + tenant + "/" + dataset + ".txt"
}
func Decode(raw []byte) (Table, error) {
	if len(raw) == 0 {
		return Table{}, nil
	}
	var e envelope
	if json.Unmarshal(raw, &e) != nil || e.Data.Table == nil {
		return nil, ErrFormat
	}
	return e.Data.Table, nil
}
func (t Table) Encode(dataset string) ([]byte, error) {
	e := envelope{Type: "keyword_table"}
	e.Data.ID, e.Data.Table = dataset, t
	return json.Marshal(e)
}

// Replace removes stale occurrences of every updated or deleted node
// before adding its current postings. Redelivery never adds duplicate IDs.
func (t Table) Replace(removed []string, updated map[string][]string) {
	drop := make(map[string]bool, len(removed)+len(updated))
	for _, id := range removed {
		drop[id] = true
	}
	for id := range updated {
		drop[id] = true
	}
	for k, ids := range t {
		rows := slices.DeleteFunc(ids, func(id string) bool { return drop[id] })
		if len(rows) == 0 {
			delete(t, k)
		} else {
			t[k] = rows
		}
	}
	nodes := make([]string, 0, len(updated))
	for id := range updated {
		nodes = append(nodes, id)
	}
	slices.Sort(nodes)
	for _, id := range nodes {
		seen := map[string]bool{}
		for _, term := range updated[id] {
			if term != "" && !seen[term] {
				t[term] = append(t[term], id)
				seen[term] = true
			}
		}
	}
}

// Candidates returns all matched IDs so the caller can apply document
// eligibility and metadata before taking top_k. Stored posting order is
// preserved for ties.
func (t Table) Candidates(terms []string) []string {
	var ids []string
	matches := map[string]int{}
	for _, term := range terms {
		seen := map[string]bool{}
		for _, id := range t[term] {
			if seen[id] {
				continue
			}
			seen[id] = true
			if matches[id] == 0 {
				ids = append(ids, id)
			}
			matches[id]++
		}
	}
	slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(matches[b], matches[a]) })
	return ids
}
