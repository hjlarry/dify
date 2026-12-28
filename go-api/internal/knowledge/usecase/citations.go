package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type citation struct {
	index    domain.Index
	hit      domain.Hit
	external domain.Object
}

func (s *Service) citations(ctx context.Context, r domain.Search, indices []domain.Index, rows []candidate, limit int) (domain.Result, []string, error) {
	var all []citation
	// External entries precede internal entries on a tie in the legacy formatter.
	for _, v := range rows {
		if v.external != nil {
			all = append(all, citation{index: v.index, hit: domain.Hit{Match: domain.Match{Score: v.Score}, Data: domain.Object{"content": v.Content}}, external: v.external})
		}
	}
	for _, k := range indices {
		var points []domain.Point
		var matches []domain.Match
		texts := map[string]string{}
		for _, v := range rows {
			if v.Dataset != k.Dataset || v.external != nil {
				continue
			}
			if v.keyword {
				matches = append(matches, domain.Match{Segment: v.Node, Document: v.Document, Score: v.Score})
				texts[v.Node] = v.Content
			} else {
				points = append(points, v.Point)
			}
		}
		if len(points)+len(matches) == 0 {
			continue
		}
		var hits []domain.Hit
		var err error
		if len(points) > 0 {
			hits, err = s.Store.VectorHits(ctx, k, points, r.Filter)
		} else {
			hits, err = s.Store.Hits(ctx, k, matches, r.Filter)
		}
		if err != nil {
			return domain.Result{}, nil, err
		}
		for _, h := range hits {
			if len(matches) > 0 && texts[h.Segment] != domain.Text(h.Data["content"]) {
				continue
			}
			all = append(all, citation{index: k, hit: h})
		}
	}
	slices.SortStableFunc(all, func(a, b citation) int { return cmp.Compare(b.hit.Score, a.hit.Score) })
	if limit > 0 && limit < len(all) {
		all = all[:limit]
	}
	var segments, parts []string
	out := domain.Result{Sources: make([]domain.Object, 0, len(all))}
	for i, v := range all {
		source, part, err := s.source(ctx, r, v, i+1)
		if err != nil {
			return domain.Result{}, nil, err
		}
		out.Sources = append(out.Sources, source)
		parts = append(parts, part)
		if v.hit.Segment != "" {
			segments = append(segments, v.hit.Segment)
		}
	}
	out.Context = strings.Join(parts, "\n")
	return out, segments, nil
}

func (s *Service) source(ctx context.Context, r domain.Search, v citation, position int) (domain.Object, string, error) {
	k, h := v.index, v.hit
	meta := domain.Object{"_source": "knowledge", "dataset_id": k.Dataset, "dataset_name": k.Name, "retriever_from": cmp.Or(r.RetrieverFrom, "workflow"), "score": h.Score, "position": position,
		"child_chunks": []domain.Object{}, "segment_id": nil, "segment_hit_count": 0, "segment_word_count": 0, "segment_position": 0, "segment_index_node_hash": nil}
	content := domain.Text(h.Data["content"])
	out := domain.Object{"metadata": meta, "files": nil, "content": content, "summary": nil}
	if v.external != nil {
		doc := maps.Clone(v.external)
		doc["score"] = h.Score
		title := domain.Text(doc["title"])
		id := title
		if raw := doc["document_id"]; raw != nil && raw != "" {
			id = fmt.Sprint(raw)
		}
		meta["document_id"], meta["document_name"], meta["doc_metadata"], meta["data_source_type"] = id, title, doc, "external"
		out["title"] = title
		return out, content, nil
	}
	meta["document_id"], meta["document_name"], meta["doc_metadata"], meta["data_source_type"] = h.Document, h.Parent["name"], h.Parent["doc_metadata"], h.Parent["data_source_type"]
	meta["segment_id"], meta["segment_hit_count"], meta["segment_word_count"], meta["segment_position"] = h.Segment, h.Data["hit_count"], h.Data["word_count"], h.Data["position"]
	if hash, _ := h.Data["index_node_hash"].(*string); hash != nil {
		meta["segment_index_node_hash"] = *hash
	}
	if len(h.Children) > 0 {
		meta["child_chunks"] = h.Children
	}
	out["title"] = h.Parent["name"]
	files, _ := h.Data["attachments"].([]domain.Object)
	signed, err := s.Files.signCitation(ctx, r.Caller, content, files)
	if err != nil {
		return nil, "", err
	}
	if len(files) > 0 {
		out["files"] = files
	}
	out["content"] = signed
	part := signed
	if answer, _ := h.Data["answer"].(*string); answer != nil && *answer != "" {
		out["content"] = "question:" + signed + " \nanswer:" + *answer
		part = "question:" + signed + " answer:" + *answer
	}
	if h.Summary != "" {
		out["summary"] = h.Summary
		part = h.Summary + "\n" + part
	}
	return out, part, nil
}

// Only the bindings of this selected segment grant upload access. Tool
// references still require the workflow user's own file scope.
func (f Files) signCitation(ctx context.Context, c domain.Caller, content string, files []domain.Object) (string, error) {
	grants := map[string]bool{}
	slices.SortFunc(files, func(a, b domain.Object) int { return cmp.Compare(domain.Text(a["id"]), domain.Text(b["id"])) })
	for _, file := range files {
		id := domain.Text(file["id"])
		grants["u"+id] = true
		file["extension"] = "." + strings.TrimLeft(domain.Text(file["extension"]), ".")
		u, err := f.URL(id, "image", false)
		if err != nil {
			return "", err
		}
		file["source_url"] = u
	}
	for _, part := range fileLink.FindAllStringSubmatch(content, -1) {
		id := strings.ToLower(part[3])
		if id == "" {
			continue
		}
		if _, ok := grants["t"+id]; ok {
			continue
		}
		u, err := f.Store.ToolFile(ctx, c.Tenant, id)
		if err != nil && !errors.Is(err, domain.ErrFile) {
			return "", err
		}
		grants["t"+id] = err == nil && u.AgentRun == "" && (c.Role == "account" || u.Actor == c.User)
	}
	return f.signLinks(content, grants, time.Now()), nil
}
