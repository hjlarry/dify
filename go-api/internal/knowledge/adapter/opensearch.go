package adapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type OpenSearch struct {
	Host                  string
	Port                  int
	Secure, SkipVerify    bool
	AuthMethod            string
	User, Password        string `json:"-"`
	AWSRegion, AWSService string
}

type openSearchIndex struct {
	elasticIndex
	serverless bool
}

func (v OpenSearch) open(ctx context.Context, k domain.Index) (openSearchIndex, error) {
	var bad openSearchIndex
	if k.Backend != "opensearch" || k.Dataset == "" || k.Tenant == "" || !collectionName.MatchString(k.Collection) || k.Collection[0] == '_' || v.Host == "" || strings.ContainsAny(v.Host, "/@?#") || v.Port < 1 || v.Port > 65535 {
		return bad, domain.ErrVectorRoute
	}
	scheme := "http://"
	if v.Secure {
		scheme = "https://"
	}
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: scheme + net.JoinHostPort(v.Host, strconv.Itoa(v.Port))}, "Authorization", 30*time.Second)
	if err != nil {
		return bad, err
	}
	serverless := false
	switch v.AuthMethod {
	case "", "basic":
		if v.User != "" || v.Password != "" {
			if v.User == "" || v.Password == "" {
				return bad, domain.ErrVectorRoute
			}
			h.key = "Basic " + base64.StdEncoding.EncodeToString([]byte(v.User+":"+v.Password))
		}
		if v.Secure && v.SkipVerify {
			// Explicit 1.21.1 OPENSEARCH_VERIFY_CERTS=false on the configured basic-auth endpoint only.
			tr := http.DefaultTransport.(*http.Transport).Clone()
			tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
			h.client.Transport = tr
		}
	case "aws_managed_iam":
		if !v.Secure || v.SkipVerify || v.AWSRegion == "" || v.AWSService != "es" && v.AWSService != "aoss" {
			return bad, domain.ErrVectorRoute
		}
		cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(v.AWSRegion))
		if err != nil {
			return bad, domain.ErrVectorRoute
		}
		signer := v4.NewSigner()
		serverless = v.AWSService == "aoss"
		h.sign = func(req *http.Request, data []byte) error {
			creds, err := cfg.Credentials.Retrieve(req.Context())
			if err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			hash := hex.EncodeToString(digest[:])
			req.Header.Set("X-Amz-Content-Sha256", hash)
			return signer.SignHTTP(req.Context(), creds, req, hash, v.AWSService, v.AWSRegion, time.Now())
		}
	default:
		return bad, domain.ErrVectorRoute
	}
	return openSearchIndex{elasticIndex{elasticClient: elasticClient{h}, name: strings.ToLower(k.Collection), dataset: k.Dataset}, serverless}, nil
}

func (v OpenSearch) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	c, err := v.open(ctx, k)
	if err != nil {
		return nil, err
	}
	return c.searchPoints(ctx, q, k.Backend)
}

// Legacy OpenSearch _ids are unrelated to metadata.doc_id. The release can
// leave duplicates after a retry, so collect every matching physical record
// and verify the total before a bulk edit. Never sort by an unmapped _id.
func (c openSearchIndex) scan(ctx context.Context, ids []string, visit func(elasticHit) error) error {
	filter := c.filter(nil)
	if len(ids) > 0 {
		filter = append(filter, fields{"terms": fields{"metadata.doc_id": ids}})
	}
	const size = 256
	req := fields{"sort": []string{"metadata.doc_id"}, "track_total_hits": true, "_source": []string{"metadata"}, "query": fields{"bool": fields{"filter": filter}}}
	if !c.serverless {
		req["seq_no_primary_term"] = true
	}
	after, total, count, limit := "", -1, 0, size
	for {
		req["size"] = limit
		page, err := c.searchPage(ctx, req)
		if errors.Is(err, errNoCollection) && total < 0 {
			return nil
		}
		if err != nil {
			return err
		}
		info := page.Hits.Total
		if info == nil || info.Relation != "eq" || info.Value < 0 || total >= 0 && total != info.Value {
			return domain.ErrVectorStore
		}
		total = info.Value
		rows := page.Hits.Hits
		if count+len(rows) > total {
			return domain.ErrVectorStore
		}
		if count+len(rows) < total {
			if len(rows) != limit {
				return domain.ErrVectorStore
			}
			// An equal-key run may cross this page. Start the next page before
			// that entire run so search_after never skips an old physical ID.
			last := rows[len(rows)-1].Source.Metadata.Node
			for len(rows) > 0 && rows[len(rows)-1].Source.Metadata.Node == last {
				rows = rows[:len(rows)-1]
			}
			if len(rows) == 0 {
				if limit == 10000 {
					return domain.ErrVectorStore
				}
				limit = min(10000, 2*limit)
				continue
			}
		}
		for _, hit := range rows {
			m := hit.Source.Metadata
			if hit.ID == "" || hit.Index != c.name || m.Dataset != c.dataset || m.Node <= after || len(ids) > 0 && !slices.Contains(ids, m.Node) {
				return domain.ErrVectorStore
			}
			if !c.serverless && (hit.Seq == nil || *hit.Seq < 0 || hit.Term < 1) {
				return domain.ErrVectorStore
			}
			if err := visit(hit); err != nil {
				return err
			}
			count++
		}
		if count == total {
			return nil
		}
		after = rows[len(rows)-1].Source.Metadata.Node
		req["search_after"] = []string{after}
		limit = size
	}
}

func (c openSearchIndex) metadata(hit elasticHit) fields {
	meta := fields{"_index": c.name, "_id": hit.ID}
	if !c.serverless {
		meta["if_seq_no"], meta["if_primary_term"] = *hit.Seq, hit.Term
	}
	return meta
}

func (c openSearchIndex) bulk(ctx context.Context, ops []elasticOp, body *bytes.Buffer) error {
	if c.serverless {
		return c.sendBatch(ctx, "/_bulk", ops, body.Bytes())
	}
	return c.writeBatch(ctx, ops, body.Bytes())
}

func (c openSearchIndex) deleteRecords(ctx context.Context, records []elasticHit) error {
	for batch := range slices.Chunk(records, 256) {
		var body bytes.Buffer
		enc := json.NewEncoder(&body)
		ops := make([]elasticOp, 0, len(batch))
		for _, r := range batch {
			if enc.Encode(fields{"delete": c.metadata(r)}) != nil {
				return domain.ErrVectorStore
			}
			ops = append(ops, elasticOp{"delete", r.ID})
		}
		if err := c.bulk(ctx, ops, &body); err != nil {
			return err
		}
	}
	return nil
}

func (c openSearchIndex) write(ctx context.Context, ids []string, points []domain.Point) error {
	old := map[string][]elasticHit{}
	err := c.scan(ctx, ids, func(hit elasticHit) error {
		node := hit.Source.Metadata.Node
		old[node] = append(old[node], hit)
		return nil
	})
	if err != nil {
		return err
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	ops := make([]elasticOp, 0, len(points))
	var stale []elasticHit
	for i, id := range ids {
		rows := old[id]
		delete(old, id)
		if points != nil {
			action, physical := "index", ""
			meta := fields{"_index": c.name}
			if !c.serverless {
				if len(rows) > 0 {
					meta, physical = c.metadata(rows[0]), rows[0].ID
					rows = rows[1:]
				} else {
					// A concurrent first insert must conflict instead of duplicating the node.
					action = "create"
					physical = strings.ReplaceAll(uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:opensearch:"+c.dataset+":"+id)).String(), "-", "")
					meta["_id"] = physical
				}
			}
			p := points[i]
			if enc.Encode(fields{action: meta}) != nil || enc.Encode(fields{"page_content": p.Content, "vector": p.Vector, "metadata": p.VectorMetadata}) != nil {
				return domain.ErrEmbedding
			}
			ops = append(ops, elasticOp{action, physical})
		}
		stale = append(stale, rows...)
	}
	if len(ops) > 0 {
		if err = c.bulk(ctx, ops, &body); err != nil {
			return err
		}
	}
	return c.deleteRecords(ctx, stale)
}

func (v OpenSearch) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if len(points) == 0 {
		return nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	ids, err := vectorPointIDs(k.Dataset, points)
	if err != nil {
		return err
	}
	if err = c.ensure(ctx, k.Backend, len(points[0].Vector)); err != nil {
		return err
	}
	for start := 0; start < len(points); start += 128 {
		end := min(start+128, len(points))
		if err = c.write(ctx, ids[start:end], points[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (v OpenSearch) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 256) {
		if err = c.write(ctx, batch, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v OpenSearch) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.Upsert(ctx, k, points)
}

func (v OpenSearch) VerifyAndPrune(ctx context.Context, k domain.Index, nodes []string) error {
	c, err := v.open(ctx, k)
	if err != nil {
		return err
	}
	remaining := make(map[string]bool, len(nodes))
	for _, id := range nodes {
		if id == "" || remaining[id] {
			return domain.ErrVectorStore
		}
		remaining[id] = true
	}
	var stale []elasticHit
	err = c.scan(ctx, nil, func(hit elasticHit) error {
		id := hit.Source.Metadata.Node
		if pending, wanted := remaining[id]; !wanted {
			stale = append(stale, hit)
		} else if !pending {
			return domain.ErrVectorStore
		} else {
			remaining[id] = false
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, pending := range remaining {
		if pending {
			return domain.ErrVectorStore
		}
	}
	return c.deleteRecords(ctx, stale)
}
