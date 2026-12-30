package usecase

import (
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (r knowledgeRow) data() ([]knowledgeRow, error) {
	if _, ok := r["data"]; ok {
		return r.rows("data")
	}
	return r.rows("items")
}

// Preserve the Python datetime representation used in MCP document summaries.
func knowledgeTime(s string) string {
	s = strings.Replace(s, " ", "T", 1)
	parsed, err := time.Parse(time.RFC3339Nano, s)
	zone := "-07:00"
	if err != nil {
		parsed, err = time.Parse("2006-01-02T15:04:05", s)
		if err != nil {
			return ""
		}
		zone = ""
	}
	layout := "2006-01-02 15:04:05"
	if parsed.Nanosecond() >= 1000 {
		layout += ".000000"
	}
	return parsed.Format(layout + zone)
}

func knowledgeDocument(row knowledgeRow, space, baseURL, id string) (domain.Object, error) {
	key := row.text("id")
	updated, created := knowledgeTime(row.text("updated_at")), knowledgeTime(row.text("created_at"))
	status := row.text("status")
	title, hasTitle := row["title"].(string)
	enabled, ok := row["enabled"].(bool)
	if _, present := row["enabled"]; !present {
		enabled = true
		ok = true
	}
	_, hasActive := row["active"]
	metadata := row.child("user_metadata")
	if key == "" || id != "" && id != key || row.text("knowledge_space_id") != space || !hasTitle || !ok || !hasActive || row.integer("row_version") < 0 || updated == "" || created == "" || metadata == nil || !slices.Contains([]string{"deleting", "failed", "pending", "ready"}, status) {
		return nil, domain.ErrRetrieval
	}
	out := domain.Object{"id": key, "title": title, "status": status, "enabled": enabled, "updatedAt": updated, "url": baseURL + "/documents/" + key}
	if row["active"] != nil {
		active := row.child("active")
		rev, size := active.integer("revision"), active.integer("size_bytes")
		if rev < 1 || size < 0 || active.text("document_asset_id") == "" || active.text("document_id") != key || active.text("knowledge_space_id") != space || active.text("mime_type") == "" {
			return nil, domain.ErrRetrieval
		}
		out["revision"] = rev
		out["mimeType"] = active.text("mime_type")
		out["sizeBytes"] = size
	}
	if id != "" {
		out["createdAt"] = created
		out["metadata"] = domain.Object(metadata)
	}
	return out, nil
}

func knowledgeDocuments(reply knowledgeRow, space, baseURL string) (domain.Object, error) {
	rows, err := reply.data()
	if err != nil {
		return nil, err
	}
	docs := make([]domain.Object, 0, len(rows))
	for _, row := range rows {
		doc, err := knowledgeDocument(row, space, baseURL, "")
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return reply.page(domain.Object{"documents": docs}, false), nil
}

func knowledgeOutline(reply knowledgeRow, space, asset, id string) (domain.Object, error) {
	if reply.text("knowledge_space_id") != space || reply.text("document_asset_id") != asset {
		return nil, domain.ErrRetrieval
	}
	var budget knowledgeBudget
	sections := []domain.Object{}
	var visit func(knowledgeRow, string) error
	visit = func(parent knowledgeRow, field string) error {
		nodes, err := parent.rows(field)
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if len(sections) >= 400 {
				break
			}
			level := node.integer("level")
			title, ok := node["title"].(string)
			if !ok || level < 1 {
				return domain.ErrRetrieval
			}
			out := domain.Object{"level": level, "title": title}
			if node.field("start_page") != nil {
				p := node.integer("start_page")
				if p < 1 {
					return domain.ErrRetrieval
				}
				out["startPage"] = p
			}
			if node.field("end_page") != nil {
				p := node.integer("end_page")
				if p < 1 {
					return domain.ErrRetrieval
				}
				out["endPage"] = p
			}
			if summary := node.text("summary"); summary != "" {
				out["summary"] = budget.take(summary, 600)
			}
			sections = append(sections, out)
			if _, ok := node["children"]; ok && len(sections) < 400 {
				if err := visit(node, "children"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(reply, "nodes"); err != nil {
		return nil, err
	}
	out := domain.Object{"documentId": id, "sections": sections}
	if len(sections) >= 400 || budget.truncated {
		out["truncated"] = true
	}
	return out, nil
}

func knowledgePassages(reply knowledgeRow, space, baseURL, id string, revision int) (domain.Object, error) {
	items, err := reply.data()
	if err != nil {
		return nil, err
	}
	var budget knowledgeBudget
	passages := []domain.Object{}
	for _, item := range items {
		enabled, ok := item["enabled"].(bool)
		if !ok || item.text("document_id") != id || item.text("knowledge_space_id") != space || item.integer("document_revision") != revision {
			return nil, domain.ErrRetrieval
		}
		if !enabled || item.text("parent_chunk_id") != "" {
			continue
		}
		text, ok := item["text"].(string)
		parts, err := item.path()
		if err != nil || !ok || item.text("id") == "" {
			return nil, domain.ErrRetrieval
		}
		passages = append(passages, domain.Object{"nodeId": item.text("id"), "sectionPath": parts, "text": budget.take(text, 6000)})
	}
	return reply.page(domain.Object{"documentId": id, "revision": revision, "passages": passages, "url": baseURL + "/documents/" + id}, budget.truncated), nil
}
