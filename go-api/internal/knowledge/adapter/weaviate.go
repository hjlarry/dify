package adapter

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Weaviate struct {
	Endpoint     domain.VectorEndpoint
	BatchSize    int
	Tokenization string
}

type weaviateClass struct {
	vectorHTTP
	class string
	named bool
	props map[string]bool
}

var weaviateName = regexp.MustCompile(`^[A-Z][_A-Za-z0-9]{0,254}$`)

func (v Weaviate) client() (vectorHTTP, error) {
	endpoint := v.Endpoint
	if endpoint.Key != "" {
		endpoint.Key = "Bearer " + endpoint.Key
	}
	return newVectorHTTP(endpoint, "Authorization", 60*time.Second)
}

func (v Weaviate) open(ctx context.Context, k domain.Index, create bool) (weaviateClass, error) {
	var c weaviateClass
	if len(k.Collection) > 0 && k.Collection[0] >= 'a' && k.Collection[0] <= 'z' {
		k.Collection = strings.ToUpper(k.Collection[:1]) + k.Collection[1:]
	}
	if k.Backend != "weaviate" || k.Dataset == "" || k.Tenant == "" || !weaviateName.MatchString(k.Collection) {
		return c, domain.ErrVectorRoute
	}
	client, err := v.client()
	if err != nil {
		return c, err
	}
	c = weaviateClass{vectorHTTP: client, class: k.Collection, props: map[string]bool{}}
	path := "/v1/schema/" + k.Collection
	var schema struct {
		Name    string `json:"class"`
		Vectors fields `json:"vectorConfig"`
		Props   []struct {
			Name string `json:"name"`
		} `json:"properties"`
	}
	expected := []fields{}
	if create {
		for _, name := range []string{"text", "document_id", "doc_id", "doc_type", "chunk_index", "is_summary", "original_chunk_id", "doc_hash", "dataset_id"} {
			prop := fields{"name": name, "dataType": []string{"text"}}
			switch name {
			case "text":
				prop["tokenization"] = cmp.Or(v.Tokenization, "word")
			case "is_summary":
				prop["dataType"] = []string{"boolean"}
			case "chunk_index":
				prop["dataType"] = []string{"int"}
			default:
				prop["tokenization"] = "field"
			}
			expected = append(expected, prop)
		}
	}
	err = c.request(ctx, "GET", path, nil, &schema)
	if errors.Is(err, errNoCollection) && create {
		req := fields{"class": c.class, "properties": expected, "vectorConfig": fields{
			"default": fields{"vectorIndexType": "hnsw", "vectorizer": fields{"none": fields{}}}}}
		// Another document might create the same class first.
		if e := c.request(ctx, "POST", "/v1/schema", req, &schema); e != nil {
			if e = c.request(ctx, "GET", path, nil, &schema); e != nil {
				return c, e
			}
		}
		err = nil
	}
	if err != nil {
		return c, err
	}
	if schema.Name != c.class {
		return c, domain.ErrVectorRoute
	}
	c.named = schema.Vectors["default"] != nil
	for _, prop := range schema.Props {
		c.props[prop.Name] = true
	}
	for _, prop := range expected {
		name := domain.Text(prop["name"])
		if c.props[name] {
			continue
		}
		if err = c.request(ctx, "POST", path+"/properties", prop, nil); err != nil {
			var latest struct {
				Props []struct {
					Name string `json:"name"`
				} `json:"properties"`
			}
			if e := c.request(ctx, "GET", path, nil, &latest); e != nil {
				return c, err
			}
			for _, field := range latest.Props {
				c.props[field.Name] = true
			}
			if !c.props[name] {
				return c, err
			}
		}
		c.props[name] = true
	}
	return c, nil
}

type weaviateRow struct {
	domain.VectorMetadata
	Text  string `json:"text"`
	Extra struct {
		ID       string      `json:"id"`
		Distance *float64    `json:"distance"`
		Score    json.Number `json:"score"`
	} `json:"_additional"`
}

func (c weaviateClass) get(ctx context.Context, args, additional string) ([]weaviateRow, error) {
	names := []string{}
	props := []string{"doc_id", "dataset_id"}
	if additional != "" {
		props = append(props, "text", "document_id", "doc_type", "is_summary", "original_chunk_id", "doc_hash")
	}
	for _, name := range props {
		if c.props[name] {
			names = append(names, name)
		}
	}
	query := "{Get{" + c.class + "(" + args + "){" + strings.Join(names, " ") + " _additional{id " + additional + "}}}}"
	return weaviateGet[weaviateRow](ctx, c, query)
}

func weaviateGet[T any](ctx context.Context, c weaviateClass, query string) ([]T, error) {
	var result struct {
		Data struct {
			Get map[string][]T `json:"Get"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := c.request(ctx, "POST", "/v1/graphql", fields{"query": query}, &result); err != nil {
		return nil, err
	}
	rows, ok := result.Data.Get[c.class]
	if !ok || len(result.Errors) > 0 {
		return nil, domain.ErrVectorStore
	}
	return rows, nil
}

func whereIDs(name string, ids []string) string {
	raw, _ := json.Marshal(ids)
	return `where:{path:["` + name + `"],operator:ContainsAny,valueText:` + string(raw) + "}"
}

func (v Weaviate) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	if q.Limit <= 0 || q.Documents != nil && len(q.Documents) == 0 {
		return nil, nil
	}
	c, err := v.open(ctx, k, false)
	if errors.Is(err, errNoCollection) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	args := "limit:" + strconv.Itoa(q.Limit)
	if len(q.Documents) > 0 {
		args += "," + whereIDs("document_id", q.Documents)
	}
	extra := "score"
	if len(q.Vector) > 0 {
		vector, err := json.Marshal(q.Vector)
		if err != nil {
			return nil, domain.ErrEmbedding
		}
		args += ",nearVector:{vector:" + string(vector)
		if c.named {
			args += `,targetVectors:["default"]`
		}
		args += "}"
		extra = "distance"
	} else {
		query, _ := json.Marshal(q.Text)
		args += `,bm25:{properties:["text"],query:` + string(query) + "}"
	}
	rows, err := c.get(ctx, args, extra)
	if err != nil {
		return nil, err
	}
	var out []domain.Point
	for _, row := range rows {
		if row.Dataset != "" && row.Dataset != k.Dataset || len(q.Documents) > 0 && !slices.Contains(q.Documents, row.Document) {
			continue
		}
		score, _ := row.Extra.Score.Float64()
		if len(q.Vector) > 0 {
			if row.Extra.Distance == nil {
				continue
			}
			score = 1 - *row.Extra.Distance
			if score <= q.Threshold {
				continue
			}
		}
		row.Node = cmp.Or(row.Node, row.Extra.ID)
		row.Dataset = k.Dataset
		out = append(out, domain.Point{VectorMetadata: row.VectorMetadata, Content: row.Text, Score: score})
	}
	return out, nil
}

// Older collections can carry a derived object UUID that differs from doc_id.
// Resolve those aliases before mutating and compare exact IDs even on tokenized
// legacy fields. Never use a text filter directly as a delete predicate.
func (c weaviateClass) aliases(ctx context.Context, dataset string, ids []string) ([]string, error) {
	if !c.props["doc_id"] {
		return nil, nil
	}
	rows, err := c.get(ctx, "limit:10000,"+whereIDs("doc_id", ids), "")
	if err != nil {
		return nil, err
	}
	var remove []string
	for _, row := range rows {
		if row.Dataset != "" && row.Dataset != dataset {
			continue
		}
		if row.Extra.ID != row.Node && slices.Contains(ids, row.Node) {
			remove = append(remove, row.Extra.ID)
		}
	}
	return remove, nil
}

func (c weaviateClass) remove(ctx context.Context, ids []string) error {
	for _, id := range ids {
		parsed, err := uuid.Parse(id)
		if err != nil {
			continue
		}
		err = c.request(ctx, "DELETE", "/v1/objects/"+c.class+"/"+parsed.String(), nil, nil)
		if err != nil && !errors.Is(err, errNoCollection) {
			return err
		}
	}
	return nil
}

func (v Weaviate) Delete(ctx context.Context, k domain.Index, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	c, err := v.open(ctx, k, false)
	if errors.Is(err, errNoCollection) {
		return nil
	}
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 100) {
		aliases, err := c.aliases(ctx, k.Dataset, batch)
		if err != nil {
			return err
		}
		if err = c.remove(ctx, append(aliases, batch...)); err != nil {
			return err
		}
	}
	return nil
}

func weaviatePointID(collection, node string) string {
	id, err := uuid.Parse(node)
	if err != nil {
		id = uuid.NewSHA1(uuid.NameSpaceURL, []byte(collection+":"+node))
	}
	return id.String()
}

func (v Weaviate) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, true)
}

func (v Weaviate) StageMigrationPoints(ctx context.Context, k domain.Index, points []domain.Point) error {
	return v.upsert(ctx, k, points, false)
}

func (v Weaviate) upsert(ctx context.Context, k domain.Index, points []domain.Point, removeAliases bool) error {
	if len(points) == 0 {
		return nil
	}
	for _, p := range points {
		if p.Dataset != k.Dataset || p.Document == "" || p.Node == "" || len(p.Vector) == 0 || len(p.Vector) != len(points[0].Vector) {
			return domain.ErrEmbedding
		}
	}
	c, err := v.open(ctx, k, true)
	if err != nil {
		return err
	}
	size := v.BatchSize
	if size < 1 {
		size = 100
	}
	for batch := range slices.Chunk(points, size) {
		objects := make([]fields, len(batch))
		ids := make([]string, len(batch))
		for i, p := range batch {
			props := fields{"text": p.Content, "doc_id": p.Node, "document_id": p.Document, "dataset_id": k.Dataset, "doc_type": p.Type, "doc_hash": p.Hash, "is_summary": p.Summary, "original_chunk_id": p.Original}
			item := fields{"class": c.class, "id": weaviatePointID(k.Collection, p.Node), "properties": props}
			if c.named {
				item["vectors"] = fields{"default": p.Vector}
			} else {
				item["vector"] = p.Vector
			}
			objects[i] = item
			ids[i] = p.Node
		}
		var aliases []string
		if removeAliases {
			aliases, err = c.aliases(ctx, k.Dataset, ids)
			if err != nil {
				return err
			}
		}
		var rows []struct {
			Result struct {
				Status string `json:"status"`
			} `json:"result"`
		}
		if e := c.request(ctx, "POST", "/v1/batch/objects", fields{"objects": objects}, &rows); e != nil {
			return e
		}
		if len(rows) != len(batch) {
			return domain.ErrVectorStore
		}
		for _, r := range rows {
			if r.Result.Status != "SUCCESS" {
				return domain.ErrVectorStore
			}
		}
		aliases = slices.DeleteFunc(aliases, func(id string) bool {
			for _, item := range objects {
				if item["id"] == id {
					return true
				}
			}
			return false
		})
		if e := c.remove(ctx, aliases); e != nil {
			return e
		}
	}
	return nil
}
