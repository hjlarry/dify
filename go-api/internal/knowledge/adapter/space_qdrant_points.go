package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type spaceQdrant struct {
	vectorHTTP
	cache  *redis.Client
	prefix string
	tidb   bool
}

func (q Qdrant) SpaceClient(ctx context.Context, scope domain.SpaceIndex, write bool, cache *redis.Client, prefix string) (domain.SpaceIndexClient, error) {
	ep := q.Endpoint
	tidb := q.TenantBinding != nil
	if tidb {
		if scope.Text() {
			return nil, domain.ErrVectorRoute
		}
		bound, err := q.TenantBinding(ctx, scope.Tenant, write)
		if err != nil {
			return nil, err
		}
		if bound.URL != "" {
			ep.URL = bound.URL
		}
		ep.Key = bound.Key
	}
	h, err := newVectorHTTP(ep, "api-key", min(q.Timeout, 60*time.Second))
	if err != nil {
		return nil, err
	}
	return &spaceQdrant{h, cache, prefix, tidb}, nil
}

func (*spaceQdrant) Close() error { return nil }

func (q *spaceQdrant) Execute(ctx context.Context, name string, r domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
	c := qdrantCollection{vectorHTTP: q.vectorHTTP, base: "/collections/" + name, tidb: q.tidb}
	info, err := c.prepareSpace(ctx, q.cache, q.prefix, name, r)
	if err != nil || info == nil {
		return nil, err
	}
	out := &domain.SpaceIndexResult{}
	switch r.Operation {
	case "upsert":
		err = c.writeSpace(ctx, r)
	case "delete":
		err = c.eraseSpace(ctx, r, info)
	case "get":
		out.Points, err = c.readSpace(ctx, r)
	case "search":
		if c.tidb && info.Fields[spacePointID].Type == "" {
			out.Matches, err = c.searchSpaceLegacy(ctx, r)
		} else {
			out.Matches, err = c.searchSpace(ctx, r)
		}
	default:
		return nil, domain.ErrVectorRoute
	}
	return out, err
}

// Legacy text collections use a normalized log-frequency sparse vector
// together with exact term filters, preserving both ranking and collisions.
func spaceLexical(text string) (fields, []string) {
	terms := map[string]int{}
	for _, token := range strings.Fields(text) {
		terms[token]++
	}
	counts := map[uint32]int{}
	for term, n := range terms {
		hash := sha256.Sum256([]byte(term))
		counts[binary.BigEndian.Uint32(hash[:4])] += n
	}
	indices := slices.Sorted(maps.Keys(counts))
	values := make([]float64, len(indices))
	var norm float64
	for i, k := range indices {
		values[i] = 1 + math.Log(float64(counts[k]))
		norm += values[i] * values[i]
	}
	norm = math.Sqrt(norm)
	for i := range values {
		values[i] /= norm
	}
	return fields{"indices": indices, "values": values}, slices.Sorted(maps.Keys(terms))
}

func (c qdrantCollection) writeSpace(ctx context.Context, r domain.SpaceRequest) error {
	points := make([]fields, 0, len(r.Points))
	for _, p := range r.Points {
		payload := fields{"generation_id": p.Generation, "content_hash": p.Hash}
		var vector any = p.Vector
		if r.Scope.Text() {
			payload["text"] = p.Text
			vector = fields{}
			if !r.Scope.Raw() {
				sparse, terms := spaceLexical(p.Text)
				vector = fields{"lexical": sparse}
				payload["terms"] = terms
			}
		} else if c.tidb {
			payload[spacePointID] = p.ID
		}
		points = append(points, fields{"id": p.ID, "vector": vector, "payload": payload})
	}
	return c.call(ctx, "PUT", "/points?wait=true", fields{"points": points}, nil)
}

func (c qdrantCollection) readSpace(ctx context.Context, r domain.SpaceRequest) ([]domain.SpacePoint, error) {
	var rows []struct {
		ID      string
		Payload map[string]json.RawMessage
		Vector  []float64
	}
	if err := c.call(ctx, "POST", "/points", fields{"ids": r.IDs, "with_payload": true, "with_vector": !r.Scope.Text()}, &rows); err != nil {
		return nil, err
	}
	out := make([]domain.SpacePoint, 0, len(rows))
	for _, row := range rows {
		p := domain.SpacePoint{ID: strings.ToLower(row.ID), Vector: row.Vector}
		if json.Unmarshal(row.Payload["generation_id"], &p.Generation) != nil || json.Unmarshal(row.Payload["content_hash"], &p.Hash) != nil {
			return nil, domain.ErrVectorStore
		}
		p.Generation = strings.ToLower(p.Generation)
		if r.Scope.Text() {
			delete(row.Payload, "terms")
			if len(row.Payload) != 3 || json.Unmarshal(row.Payload["text"], &p.Text) != nil {
				return nil, domain.ErrVectorStore
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func spaceSelector(ids []string) fields {
	return fields{"key": spacePointID, "match": fields{"any": ids}}
}

func (c qdrantCollection) searchSpace(ctx context.Context, r domain.SpaceRequest) ([]domain.SpaceMatch, error) {
	must := []fields{{"has_id": r.IDs}}
	if c.tidb {
		must[0] = spaceSelector(r.IDs)
	}
	body := fields{"limit": r.Limit, "with_payload": c.tidb, "with_vector": false}
	var hits []domain.SpaceMatch
	if r.Scope.Raw() {
		must = append(must, fields{"key": "text", "match": fields{"text": r.Query}})
		body["filter"] = fields{"must": must}
		var result struct{ Points []struct{ ID string } }
		if err := c.call(ctx, "POST", "/points/scroll", body, &result); err != nil || result.Points == nil {
			return nil, domain.ErrVectorStore
		}
		for _, p := range result.Points {
			hits = append(hits, domain.SpaceMatch{ID: p.ID})
		}
		return hits, nil
	}
	if r.Scope.Text() {
		sparse, terms := spaceLexical(r.Query)
		body["vector"] = fields{"name": "lexical", "vector": sparse}
		for _, term := range terms {
			must = append(must, fields{"key": "terms", "match": fields{"value": term}})
		}
	} else {
		body["vector"] = r.Vector
	}
	body["filter"] = fields{"must": must}
	if err := c.call(ctx, "POST", "/points/search", body, &hits); err != nil {
		return nil, err
	}
	return hits, nil
}

// Earlier TiDB gateways acknowledge a multi-ID delete without removing
// points. Prefer the indexed selector, otherwise delete each old ID once.
func (c qdrantCollection) eraseSpace(ctx context.Context, r domain.SpaceRequest, info *spaceQdrantSchema) error {
	remove := func(ctx context.Context, body fields) error {
		err := c.call(ctx, "POST", "/points/delete?wait=true", body, nil)
		if !r.Scope.Text() && errors.Is(err, errNoCollection) {
			return nil
		}
		return err
	}
	if !c.tidb {
		if err := remove(ctx, fields{"points": r.IDs}); err != nil {
			return err
		}
	} else if info.Fields[spacePointID].Type == "keyword" {
		if err := remove(ctx, fields{"filter": fields{"must": []fields{spaceSelector(r.IDs)}}}); err != nil {
			return err
		}
	} else {
		if len(info.Fields) == 0 {
			if err := c.addKeyword(ctx, "content_hash"); err != nil {
				return err
			}
		}
		group, work := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for _, id := range r.IDs {
			if work.Err() != nil {
				break
			}
			group.Go(func() error { return remove(work, fields{"points": []string{id}}) })
		}
		if err := group.Wait(); err != nil {
			return err
		}
	}
	var remain []json.RawMessage
	err := c.call(ctx, "POST", "/points", fields{"ids": r.IDs, "with_payload": false, "with_vector": false}, &remain)
	if !r.Scope.Text() && errors.Is(err, errNoCollection) {
		return nil
	}
	if err != nil || len(remain) > 0 {
		return domain.ErrVectorStore
	}
	return nil
}

// Pre-index TiDB collections cannot be searched with a native HasId filter.
// Fetch only authorized IDs and rank them locally without rewriting payloads.
func (c qdrantCollection) searchSpaceLegacy(ctx context.Context, r domain.SpaceRequest) ([]domain.SpaceMatch, error) {
	buckets := make([][]domain.SpaceMatch, (len(r.IDs)+63)/64)
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i := range buckets {
		if work.Err() != nil {
			break
		}
		ids := r.IDs[i*64 : min(i*64+64, len(r.IDs))]
		group.Go(func() error {
			var rows []struct {
				ID     string
				Vector []float64
			}
			if err := c.call(work, "POST", "/points", fields{"ids": ids, "with_payload": false, "with_vector": true}, &rows); err != nil {
				return err
			}
			seen := map[string]bool{}
			for _, row := range rows {
				if seen[row.ID] || !slices.Contains(ids, row.ID) || !r.Scope.ValidVector(row.Vector) {
					return domain.ErrVectorStore
				}
				seen[row.ID] = true
				score := max(-1.0, min(1.0, domain.Cosine(r.Vector, row.Vector)))
				buckets[i] = append(buckets[i], domain.SpaceMatch{ID: row.ID, Score: &score})
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return domain.TopSpaceMatches(slices.Concat(buckets...), r.Limit), nil
}
