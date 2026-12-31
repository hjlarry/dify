package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func indexPoints(w domain.IndexWork, pending string) (points []domain.Point, drop, files, unbound []string) {
	add := func(v domain.IndexNode, live bool, parent string) {
		if !live {
			if v.Node != "" {
				drop = append(drop, v.Node)
			}
			return
		}
		m := domain.VectorMetadata{Node: v.Node, Hash: v.Hash, Type: "text", Dataset: w.Index.Dataset, Document: w.Source.Document, Summary: parent != "", Original: parent}
		points = append(points, domain.Point{VectorMetadata: m, Content: v.Content})
	}
	for _, seg := range w.Segments {
		live := w.Publish(seg)
		if pending != "" {
			for _, summary := range seg.Summaries {
				if summary.Node == pending {
					add(summary, live && w.Source.NeedSummary && w.Source.Summary["enable"] == true && summary.Enabled && summary.Status == "generating", seg.ID)
				}
			}
			continue
		}
		if w.Source.Form == "hierarchical_model" {
			for _, child := range seg.Children {
				add(child, live, "")
			}
		} else {
			add(seg.IndexNode, live, "")
		}
		for _, summary := range seg.Summaries {
			add(summary, live && summary.Enabled && summary.Status == "completed", seg.ID)
		}
		if w.Index.Multimodal {
			if live {
				files = append(files, seg.Files...)
			} else {
				unbound = append(unbound, seg.Files...)
			}
		}
	}
	slices.Sort(files)
	return points, drop, slices.Compact(files), unbound
}

func (s *Service) embedPoints(ctx context.Context, a domain.Scope, w domain.IndexWork, points []domain.Point, files []string) ([]domain.Point, error) {
	if len(points) == 0 && len(files) == 0 {
		return nil, nil
	}
	k := w.Index
	m, err := s.model(ctx, a, "text-embedding", k.ModelProvider, k.Model)
	if err != nil {
		return nil, err
	}
	for batch := range slices.Chunk(points, 256) {
		texts := make([]string, len(batch))
		for i, p := range batch {
			if p.Node == "" || p.Content == "" {
				return nil, domain.ErrNoChunks
			}
			texts[i] = p.Content
		}
		vectors, err := s.embed(ctx, m, "document", texts, nil)
		if err != nil {
			return nil, err
		}
		for i := range batch {
			batch[i].Vector = vectors[i]
		}
	}
	if len(files) > 0 {
		vectors, err := s.embed(ctx, m, "document", nil, files)
		if err != nil {
			return nil, err
		}
		for i, id := range files {
			u, err := s.Files.Store.Upload(ctx, k.Tenant, id)
			if err != nil {
				return nil, err
			}
			meta := domain.VectorMetadata{Dataset: k.Dataset, Document: id, Node: id, Type: "image"}
			points = append(points, domain.Point{VectorMetadata: meta, Content: u.Name, Vector: vectors[i]})
		}
	}
	return points, nil
}

func (s *Service) writeVectors(ctx context.Context, j domain.Job, a domain.Scope, w domain.IndexWork) error {
	k := w.Index
	old := domain.Index{Tenant: j.Tenant, Dataset: j.Dataset, Backend: domain.Text(j.Details["backend"]), Collection: domain.Text(j.Details["collection"])}
	_, specified := j.Details["backend"]
	if !specified {
		old = k
	}
	if specified && old.Backend == "lindorm" {
		if e := old.RestoreLindorm(j.Details); e != nil {
			return e
		}
		old.Pinned = true
	}
	var points []domain.Point
	var files, drop, detached []string
	var err error
	if w.Current && k.Technique == "high_quality" {
		if s.Vectors[k.Backend] == nil {
			return domain.ErrVectorRoute
		}
		points, drop, files, detached = indexPoints(w, domain.Text(j.Details["summary_node"]))
		if j.Details["rebuild"] == true && len(points) > 0 && s.Auth.Config.Edition == "CLOUD" && k.Backend == "tidb_on_qdrant" {
			m, e := s.model(ctx, a, "text-embedding", k.ModelProvider, k.Model)
			if e != nil {
				return e
			}
			if e = s.reservePoints(ctx, a, w.Source.Document, len(points)+len(files), points[0].Content, m); e != nil {
				return e
			}
		}
		points, err = s.embedPoints(ctx, a, w, points, files)
		if err != nil {
			return err
		}
		if w.Initial && len(points) == 0 && w.Source.Enabled {
			return domain.ErrNoChunks
		}
	}
	if err = k.BindDimension(points); err != nil {
		return err
	}
	same := !specified || k.SameCollection(old)
	previous := j.IDs("nodes")
	if j.Details["multimodal"] == true {
		if same {
			detached = append(detached, j.IDs("files")...)
		} else {
			previous = append(previous, j.IDs("files")...)
		}
	}
	if same {
		drop = append(drop, previous...)
		previous = nil
	}
	return s.Store.PublishVectors(ctx, j, a, w, detached, func(ctx context.Context, shared []string) error {
		keep := make(map[string]bool, len(points)+len(shared))
		for _, id := range shared {
			keep[id] = true
		}
		for _, p := range points {
			keep[p.Node] = true
		}
		if len(points) > 0 {
			if !k.Pinned {
				if e := s.Store.PinIndex(ctx, j, k); e != nil {
					return e
				}
			}
			if e := s.Vectors[k.Backend].Upsert(ctx, k, points); e != nil {
				return e
			}
		}
		stale := append(drop, detached...)
		stale = slices.DeleteFunc(stale, func(id string) bool { return id == "" || keep[id] })
		if len(stale) > 0 {
			backend := s.Vectors[k.Backend]
			if backend == nil {
				return domain.ErrVectorRoute
			}
			slices.Sort(stale)
			if e := backend.Delete(ctx, k, slices.Compact(stale)); e != nil {
				return e
			}
		}
		if len(previous) > 0 && old.Backend != "" {
			backend := s.Vectors[old.Backend]
			if backend == nil {
				return domain.ErrVectorRoute
			}
			return backend.Delete(ctx, old, previous)
		}
		return nil
	})
}

func (s *Service) Close() {
	for _, store := range s.Vectors {
		if c, ok := store.(interface{ Close() }); ok {
			c.Close()
		}
	}
}
