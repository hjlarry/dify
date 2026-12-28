package domain

import (
	"cmp"
	"slices"
)

// PointMatch carries a single current binding. A physical image vector can
// match several segments, even in different documents of the same dataset.
type PointMatch struct {
	Point
	Segment, Owner, Kind, ID string
	Position                 int
}

// GroupPoints follows the hit testing contract: summary replaces a plain
// segment score, while child and image scores compete with the summary.
func GroupPoints(rows []PointMatch) []Match {
	indices := map[string]int{}
	matches := make([]Match, 0, len(rows))
	type evidence struct {
		summary, direct, related float64
	}
	scores := make([]evidence, 0, len(rows))
	for _, r := range rows {
		i, ok := indices[r.Segment]
		if !ok {
			i = len(matches)
			indices[r.Segment] = i
			matches = append(matches, Match{Segment: r.Segment, Document: r.Owner})
			scores = append(scores, evidence{})
		}
		m, sc := &matches[i], &scores[i]
		switch r.Kind {
		case "child":
			m.Children = append(m.Children, Object{"id": r.ID, "position": r.Position, "content": r.Content, "score": r.Score})
			sc.related = max(sc.related, r.Score)
		case "image":
			if !slices.Contains(m.Files, r.ID) {
				m.Files = append(m.Files, r.ID)
			}
			sc.related = max(sc.related, r.Score)
		case "summary":
			if m.Summary == "" || r.Score > sc.summary {
				m.Summary = r.Content
				sc.summary = r.Score
			}
		default:
			sc.direct = max(sc.direct, r.Score)
		}
	}
	for i := range matches {
		m, sc := &matches[i], scores[i]
		if m.Summary != "" {
			sc.direct = sc.summary
		}
		m.Score = max(sc.direct, sc.related)
		slices.SortStableFunc(m.Children, func(a, b Object) int { return cmp.Compare(b["score"].(float64), a["score"].(float64)) })
	}
	slices.SortStableFunc(matches, func(a, b Match) int { return cmp.Compare(b.Score, a.Score) })
	return matches
}
