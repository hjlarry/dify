package usecase

import (
	"cmp"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Only look up declared service fields. Metadata and text stay verbatim.
type knowledgeRow domain.Object

func (r knowledgeRow) field(key string) any {
	if v, ok := r[key]; ok {
		return v
	}
	if !strings.Contains(key, "_") {
		return nil
	}
	parts := strings.Split(key, "_")
	for i := 1; i < len(parts); i++ {
		v := parts[i]
		parts[i] = strings.ToUpper(v[:1]) + v[1:]
	}
	return r[strings.Join(parts, "")]
}
func (r knowledgeRow) text(key string) string { v, _ := r.field(key).(string); return v }
func (r knowledgeRow) child(key string) knowledgeRow {
	v, _ := r.field(key).(domain.Object)
	return knowledgeRow(v)
}
func (r knowledgeRow) rows(key string) ([]knowledgeRow, error) {
	items, ok := r.field(key).([]any)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	out := make([]knowledgeRow, len(items))
	for i, item := range items {
		obj, ok := item.(domain.Object)
		if !ok {
			return nil, domain.ErrRetrieval
		}
		out[i] = knowledgeRow(obj)
	}
	return out, nil
}

func (r knowledgeRow) integer(key string) int {
	v, ok := r.field(key).(json.Number)
	if ok {
		if n, err := strconv.Atoi(v.String()); err == nil && n >= 0 {
			return n
		}
	}
	return -1
}
func (r knowledgeRow) path() ([]string, error) {
	raw := r.field("section_path")
	if raw == nil {
		return []string{}, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, domain.ErrRetrieval
		}
		out[i] = s
	}
	return out, nil
}
func (r knowledgeRow) page(out domain.Object, truncated bool) domain.Object {
	if c := r.text("next_cursor"); c != "" {
		out["nextCursor"] = c
	}
	if truncated {
		out["truncated"] = true
	}
	return out
}

func knowledgeScore(raw any) (float64, error) {
	n, ok := raw.(json.Number)
	if !ok {
		return 0, domain.ErrRetrieval
	}
	v, err := n.Float64()
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, domain.ErrRetrieval
	}
	return strconv.ParseFloat(strconv.FormatFloat(v, 'f', 3, 64), 64)
}

const knowledgeResultChars = 24000
const knowledgeReadChars = 20000

type knowledgeBudget struct {
	used      int
	truncated bool
}

func (b *knowledgeBudget) take(text string, limit int) string {
	allowed := min(knowledgeResultChars-b.used, limit)
	if len(text) <= allowed {
		b.used += utf8.RuneCountInString(text)
		return text
	}
	remaining := allowed
	for i := range text {
		if remaining == 0 {
			b.truncated = true
			b.used += allowed
			return text[:i] + "…"
		}
		remaining--
	}
	b.used += allowed - remaining
	return text
}

func knowledgeReadText(text string) (string, bool) {
	if len(text) <= knowledgeReadChars {
		return text, false
	}
	n := 0
	for i := range text {
		if n == knowledgeReadChars {
			return text[:i], true
		}
		n++
	}
	return text, false
}

func knowledgeSearch(reply knowledgeRow, baseURL string, maximum int) (domain.Object, error) {
	items, err := reply.rows("items")
	if err != nil {
		return nil, err
	}
	n := min(len(items), cmp.Or(maximum, 10))
	results := make([]domain.Object, 0, n)
	var budget knowledgeBudget
	for _, item := range items[:n] {
		citation := item.child("citation")
		version := citation.integer("logical_document_revision")
		if citation.field("logical_document_revision") == nil {
			version = citation.integer("document_version")
		}
		title := citation.field("document_title")
		_, titleOK := title.(string)
		sections, err := citation.path()
		if err != nil || version < 1 || title != nil && !titleOK {
			return nil, domain.ErrRetrieval
		}
		doc := domain.Object{"title": title, "revision": version}
		if id := citation.text("logical_document_id"); id != "" {
			doc["id"] = id
			doc["url"] = baseURL + "/documents/" + id
		}
		score, err := knowledgeScore(item["score"])
		if err != nil {
			return nil, err
		}
		row := domain.Object{"nodeId": item.text("node_id"), "score": score, "document": doc, "sectionPath": sections, "text": budget.take(item.text("text"), 3000)}
		if citation.field("page_number") != nil {
			p := citation.integer("page_number")
			if p < 0 {
				return nil, domain.ErrRetrieval
			}
			row["page"] = p
		}
		results = append(results, row)
	}
	out := domain.Object{"mode": reply.text("mode"), "results": results}
	if n < len(items) || budget.truncated {
		out["truncated"] = true
	}
	return out, nil
}

func knowledgeFiles(tool string, args domain.Object, reply knowledgeRow) (domain.Object, error) {
	path, _ := args["path"].(string)
	if tool == "read_chunk" {
		node, citation := reply.child("node"), reply.child("citation")
		sections, err := citation.path()
		if err != nil {
			return nil, err
		}
		text, truncated := knowledgeReadText(node.text("text"))
		kind, _ := node["kind"].(string)
		out := domain.Object{"nodeId": args["nodeId"], "kind": nil, "sectionPath": sections, "text": text}
		if kind != "" {
			out["kind"] = kind
		}
		if page := citation.integer("page_number"); page >= 0 {
			out["page"] = page
		}
		if truncated {
			out["truncated"] = true
		}
		return out, nil
	}
	truncated, ok := reply["truncated"].(bool)
	if !ok || reply.text("path") == "" {
		return nil, domain.ErrRetrieval
	}
	switch tool {
	case "browse":
		items, err := reply.rows("items")
		if err != nil {
			return nil, err
		}
		entries := make([]domain.Object, 0, len(items))
		for _, item := range items {
			kind := item.text("kind")
			if kind != "directory" && kind != "resource" || item.text("path") == "" || item.child("metadata") == nil {
				return nil, domain.ErrRetrieval
			}
			row := domain.Object{"kind": kind, "name": item.text("name"), "path": item.text("path")}
			if rt := item.text("resource_type"); rt != "" {
				row["resourceType"] = rt
			}
			entries = append(entries, row)
		}
		return reply.page(domain.Object{"path": cmp.Or(path, "/knowledge"), "entries": entries}, truncated), nil
	case "grep":
		items, err := reply.rows("matches")
		if err != nil {
			return nil, err
		}
		var budget knowledgeBudget
		matches := make([]domain.Object, 0, len(items))
		for _, item := range items {
			kind := item.text("kind")
			snippet, ok := item["snippet"].(string)
			if !ok || kind != "node" && kind != "segment" || item.text("path") == "" || item.child("metadata") == nil || item.integer("start_offset") < 0 || item.integer("end_offset") < 0 {
				return nil, domain.ErrRetrieval
			}
			row := domain.Object{"path": item.text("path"), "snippet": budget.take(snippet, 1000)}
			if id := item.text("node_id"); id != "" {
				row["nodeId"] = id
			}
			matches = append(matches, row)
		}
		out := reply.page(domain.Object{"matches": matches}, truncated || budget.truncated)
		limit, _ := args["limit"].(int)
		if out["nextCursor"] != nil && len(matches) < cmp.Or(limit, 20) {
			out["note"] = "Not everything was searched yet. Call again with nextCursor to continue."
		}
		return out, nil
	case "read_path":
		content, ok := reply.field("content_type").(string)
		raw, valid := reply["text"].(string)
		if !ok || !valid {
			return nil, domain.ErrRetrieval
		}
		text, cut := knowledgeReadText(raw)
		return reply.page(domain.Object{"path": path, "contentType": content, "text": text}, cut || truncated), nil
	}
	return nil, domain.ErrSpaceRequest
}
