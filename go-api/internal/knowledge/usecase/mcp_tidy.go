package usecase

import (
	"fmt"
	"slices"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func knowledgeBases(console string, selected int, visible []string, g domain.SpaceGrant, reply knowledgeRow) (domain.Object, error) {
	summaries := map[string]knowledgeRow{}
	if reply != nil {
		rows, err := reply.rows("items")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			i := slices.Index(g.Spaces, row.text("knowledge_space_id"))
			if i < 0 || i >= len(g.Batch) || summaries[g.Batch[i]] != nil {
				return nil, domain.ErrRetrieval
			}
			summaries[g.Batch[i]] = row
		}
	}
	items := make([]domain.Object, 0, len(visible))
	for _, id := range visible {
		summary := summaries[id]
		out := domain.Object{"id": id, "name": summary.text("name"), "url": console + "/datasets/new/" + id + "/documents"}
		if desc := summary.text("description"); desc != "" {
			out["description"] = desc
		}
		items = append(items, out)
	}
	result := domain.Object{"knowledgeBases": items}
	if missing := selected - len(items); missing > 0 {
		result["note"] = fmt.Sprintf("%d knowledge base(s) chosen for this connection are no longer available (deleted, unshared or blocked for agents).", missing)
	}
	return result, nil
}

func tidyKind(row knowledgeRow) bool {
	return slices.Contains([]string{"duplicate", "similar", "conflict"}, row.text("kind")) && slices.Contains([]string{"open", "dismissed", "reviewed", "disabled", "outdated"}, row.text("status"))
}

func knowledgeTidy(baseURL string, summary, page, settings knowledgeRow) (domain.Object, error) {
	enabled, ok := settings["enabled"].(bool)
	conflicts, valid := settings["conflicts"].(bool)
	progress := summary.child("documents")
	pending, scanning, complete, failed := progress.integer("pending"), progress.integer("scanning"), progress.integer("complete"), progress.integer("failed")
	if !ok || !valid || min(pending, scanning, complete, failed) < 0 {
		return nil, domain.ErrRetrieval
	}
	tidy := domain.Object{"enabled": enabled, "conflictDetection": enabled && conflicts, "documents": domain.Object{"pending": pending, "scanning": scanning, "complete": complete, "failed": failed}}
	if settings.field("last_error") != nil {
		value := settings.text("last_error")
		if !slices.Contains([]string{"scan_failed", "authorization_failed", "model_unavailable"}, value) {
			return nil, domain.ErrRetrieval
		}
		tidy["lastError"] = value
	}
	out := domain.Object{"tidy": tidy, "reviewUrl": baseURL + "/tidy"}
	switch {
	case !enabled:
		out["note"] = "Tidy is turned off for this knowledge base, so nothing was checked: no findings does not mean there are no duplicates or conflicts. Its managers can turn it on at reviewUrl."
	case pending+scanning > 0:
		out["note"] = fmt.Sprintf("Tidy is still scanning (%d of %d documents done); findings may be incomplete.", complete, complete+pending+scanning+failed)
	case !conflicts:
		out["note"] = "Conflict detection is off: only duplicate and similar documents are reported."
	}
	counts, err := summary.rows("findings")
	if err != nil {
		return nil, err
	}
	totals := make([]domain.Object, 0, len(counts))
	for _, row := range counts {
		count := row.integer("count")
		if !tidyKind(row) || count < 0 {
			return nil, domain.ErrRetrieval
		}
		totals = append(totals, domain.Object{"kind": row.text("kind"), "status": row.text("status"), "count": count})
	}
	out["counts"] = totals
	findings, err := page.rows("items")
	if err != nil {
		return nil, err
	}
	var budget knowledgeBudget
	rows := make([]domain.Object, 0, len(findings))
	for _, row := range findings {
		reason, ok := row["reason"].(string)
		if !ok || !tidyKind(row) || row.text("id") == "" {
			return nil, domain.ErrRetrieval
		}
		finding := domain.Object{"id": row.text("id"), "kind": row.text("kind"), "status": row.text("status"), "reason": reason}
		if row["similarity"] != nil {
			score, err := knowledgeScore(row["similarity"])
			if err != nil {
				return nil, err
			}
			finding["similarity"] = score
		}
		for _, side := range []string{"left", "right"} {
			v := row.child(side)
			id, rev := v.text("document_id"), v.integer("revision")
			title, ok := v["title"].(string)
			text, valid := v["text"].(string)
			if !ok || !valid || id == "" || rev < 1 {
				return nil, domain.ErrRetrieval
			}
			finding[side] = domain.Object{"documentId": id, "revision": rev, "title": title, "text": budget.take(text, 1500), "url": baseURL + "/documents/" + id}
		}
		rows = append(rows, finding)
	}
	out["findings"] = rows
	return page.page(out, budget.truncated), nil
}
