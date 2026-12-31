package adapter

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Upstash stores 1.21.1 records from all collections in the default
// namespace. The collection name alone does not scope any operation.
type Upstash struct{ Endpoint domain.VectorEndpoint }

type upstashIndex struct {
	vectorHTTP
	dataset string
}

func (v Upstash) open(k domain.Index) (upstashIndex, error) {
	ep := v.Endpoint
	u, err := url.Parse(ep.URL)
	if k.Backend != "upstash" || k.Tenant == "" || !collectionName.MatchString(k.Dataset) || !collectionName.MatchString(k.Collection) || ep.Key == "" || err != nil ||
		(u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost") {
		return upstashIndex{}, domain.ErrVectorRoute
	}
	ep.Key = "Bearer " + ep.Key
	c, err := newVectorHTTP(ep, "Authorization", 30*time.Second)
	return upstashIndex{c, k.Dataset}, err
}

func (c upstashIndex) post(ctx context.Context, path string, body, out any) error {
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := c.request(ctx, "POST", path, body, &response); err != nil {
		return err
	}
	if response.Error != "" || string(response.Result) == "null" || json.Unmarshal(response.Result, out) != nil {
		return domain.ErrVectorStore
	}
	return nil
}

func (c upstashIndex) filter(field string, ids []string) (string, error) {
	filter := "dataset_id = '" + c.dataset + "'"
	if len(ids) == 0 {
		return filter, nil
	}
	for _, id := range ids {
		if !collectionName.MatchString(id) {
			return "", domain.ErrVectorRoute
		}
	}
	return filter + " AND " + field + " IN ('" + strings.Join(ids, "', '") + "')", nil
}

type upstashMetadata struct {
	domain.VectorMetadata
	Stable bool `json:"dify_stable_id,omitempty"`
}

type upstashRecord struct {
	ID       string          `json:"id"`
	Metadata upstashMetadata `json:"metadata"`
	Data     *string         `json:"data"`
	Score    *float64        `json:"score"`
}

func (v Upstash) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if len(q.Vector) == 0 {
		return nil, nil
	}
	c, err := v.open(k)
	if err != nil {
		return nil, err
	}
	filter, err := c.filter("document_id", q.Documents)
	if err != nil {
		return nil, err
	}
	req := fields{"vector": q.Vector, "topK": q.Limit, "filter": filter, "includeMetadata": true, "includeData": true, "includeVectors": false}
	var rows []upstashRecord
	if err = c.post(ctx, "/query", req, &rows); err != nil {
		return nil, err
	}
	var out []domain.Point
	for _, row := range rows {
		m := row.Metadata.VectorMetadata
		if m.Dataset != k.Dataset || m.Node == "" || m.Document == "" || row.Data == nil || row.Score == nil || *row.Score < q.Threshold || len(q.Documents) > 0 && !slices.Contains(q.Documents, m.Document) {
			continue
		}
		out = append(out, domain.Point{VectorMetadata: m, Content: *row.Data, Score: *row.Score})
	}
	return out, nil
}

func (c upstashIndex) remove(ctx context.Context, req fields) error {
	var result struct {
		Deleted *int `json:"deleted"`
	}
	if err := c.post(ctx, "/delete", req, &result); err != nil {
		return err
	}
	if result.Deleted == nil || *result.Deleted < 0 {
		return domain.ErrVectorStore
	}
	return nil
}

func (c upstashIndex) removeNodes(ctx context.Context, ids []string, aliasesOnly bool) error {
	for batch := range slices.Chunk(ids, 128) {
		filter, err := c.filter("doc_id", batch)
		if err != nil {
			return err
		}
		if aliasesOnly {
			filter += " AND HAS NOT FIELD dify_stable_id"
		}
		if err := c.remove(ctx, fields{"filter": filter}); err != nil {
			return err
		}
	}
	return nil
}

func (v Upstash) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	return c.removeNodes(ctx, ids, false)
}

func (c upstashIndex) key(node string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:upstash:"+c.dataset+":"+node)).String()
}

func (v Upstash) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, true)
}

func (v Upstash) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, false)
}

func (v Upstash) upsert(ctx context.Context, k domain.Index, points []domain.Point, clean bool) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.open(k)
	if err != nil {
		return err
	}
	nodes, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	for _, p := range points {
		if !collectionName.MatchString(p.Node) || !collectionName.MatchString(p.Document) {
			return domain.ErrEmbedding
		}
	}
	for batch := range slices.Chunk(points, 64) {
		items := make([]fields, 0, len(batch))
		for _, p := range batch {
			items = append(items, fields{"id": c.key(p.Node), "vector": p.Vector, "metadata": upstashMetadata{p.VectorMetadata, true}, "data": p.Content})
		}
		var result string
		if err = c.post(ctx, "/upsert", items, &result); err != nil {
			return err
		}
		if result != "Success" {
			return domain.ErrVectorStore
		}
	}
	// Legacy records have random physical UUIDs. Do not discard them until
	// the new writes succeed, or during a staged migration.
	if clean {
		return c.removeNodes(ctx, nodes, true)
	}
	return nil
}

func (v Upstash) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(k)
	if err != nil {
		return err
	}
	missing := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		if !collectionName.MatchString(node) || missing[node] {
			return domain.ErrVectorStore
		}
		missing[node] = true
	}
	// Range cursors are offsets. Deleting inside the loop could skip records.
	var stale []string
	seen := map[string]bool{}
	for cursor := "0"; cursor != ""; {
		if seen[cursor] {
			return domain.ErrVectorStore
		}
		seen[cursor] = true
		var page struct {
			Next  *string         `json:"nextCursor"`
			Items []upstashRecord `json:"vectors"`
		}
		if err := c.post(ctx, "/range", fields{"cursor": cursor, "limit": 256, "includeMetadata": true}, &page); err != nil {
			return err
		}
		if page.Next == nil || page.Items == nil {
			return domain.ErrVectorStore
		}
		for _, item := range page.Items {
			m := item.Metadata
			if m.Dataset != k.Dataset {
				continue
			}
			if item.ID == "" || m.Document == "" || m.Node == "" {
				return domain.ErrVectorStore
			}
			if m.Stable != (item.ID == c.key(m.Node)) {
				return domain.ErrVectorStore
			}
			if want, ok := missing[m.Node]; m.Stable && ok {
				if !want {
					return domain.ErrVectorStore
				}
				missing[m.Node] = false
			} else {
				stale = append(stale, item.ID)
			}
		}
		cursor = *page.Next
	}
	for _, absent := range missing {
		if absent {
			return domain.ErrVectorStore
		}
	}
	for ids := range slices.Chunk(stale, 256) {
		if err := c.remove(ctx, fields{"ids": ids}); err != nil {
			return err
		}
	}
	return nil
}
