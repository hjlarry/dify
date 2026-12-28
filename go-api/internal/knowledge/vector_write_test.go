package knowledge_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type vectorFixture struct {
	mu     sync.Mutex
	rows   map[string]domain.Point
	fail   bool
	calls  []domain.VectorQuery
	search func(domain.Index, domain.VectorQuery) []domain.Point
}

func (v *vectorFixture) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, p := range points {
		if p.Node == "" || p.Dataset != k.Dataset || k.Collection == "" || len(p.Vector) != 2 {
			return domain.ErrVectorRoute
		}
		v.rows[p.Node] = p
		if v.fail {
			return domain.ErrVectorStore
		}
	}
	return nil
}
func (v *vectorFixture) Delete(ctx context.Context, k domain.Index, ids []string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range ids {
		if p, ok := v.rows[id]; ok && p.Dataset == k.Dataset {
			delete(v.rows, id)
		}
	}
	return nil
}
func (v *vectorFixture) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, q)
	if v.search != nil {
		return v.search(k, q), nil
	}
	if v.fail {
		return nil, domain.ErrVectorStore
	}
	var out []domain.Point
	for _, p := range v.rows {
		if p.Dataset != k.Dataset || q.Documents != nil && !slices.Contains(q.Documents, p.Document) {
			continue
		}
		p.Score = .8
		out = append(out, p)
	}
	return out[:min(q.Limit, len(out))], nil
}

func (c *fixture) vectors() *vectorFixture {
	v := &vectorFixture{rows: map[string]domain.Point{}}
	c.svc.Vectors = map[string]domain.VectorStore{"qdrant": v}
	c.svc.Embedding = &tinyVectors{}
	return v
}
func TestVectorIndexRedelivery(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "vectors")
	v := c.vectors()
	doc := c.createText(key, ds, "news", "old!!older", object{"process_rule": customRule()})
	c.ingest()
	j := c.claim("refresh")
	v.fail = true
	if err := c.svc.Refresh(ctx, j); !errors.Is(err, domain.ErrVectorStore) || len(v.rows) != 1 || c.readSource(j).Completed {
		t.Fatal(err, len(v.rows))
	}
	c.expire(j)
	v.fail = false
	c.refresh()
	k, err := c.svc.Store.Index(ctx, c.Tenant, ds)
	if err != nil || !k.Pinned || len(v.rows) != 2 || !c.readSource(j).Completed || len(c.svc.Embedding.(*tinyVectors).texts) != 2 {
		t.Fatal(k, err, v.rows)
	}
	path := "/" + ds + "/documents/" + doc
	c.call(key, "POST", path+"/update-by-text", object{"name": "new", "text": "current"}, 200)
	c.ingest()
	c.refresh()
	if err = c.svc.CleanFiles(ctx, c.claim("files")); err != nil {
		t.Fatal(err)
	}
	if len(v.rows) != 1 {
		t.Fatal(v.rows)
	}
	for _, p := range v.rows {
		if p.Content != "current" || p.Document != doc || p.Type != "text" || p.Hash != domain.TextHash("current") {
			t.Fatal(p)
		}
	}
	for _, action := range []string{"disable", "enable"} {
		c.call(key, "PATCH", "/"+ds+"/documents/status/"+action, object{"document_ids": []string{doc}}, 200)
		c.refresh()
		if (action == "disable") != (len(v.rows) == 0) {
			t.Fatal(action, v.rows)
		}
	}
	c.call(key, "DELETE", "/"+ds, nil, 204)
	if err = c.svc.Refresh(ctx, c.claim("purge")); err != nil || len(v.rows) != 0 {
		t.Fatal(err, v.rows)
	}
}

type imageModel struct {
	tinyVectors
	files int
}

func (m *imageModel) EmbedFiles(ctx context.Context, model provider.Model, docs []object, kind string) (object, error) {
	if len(docs) != 1 || docs[0]["content_type"] != "image" || docs[0]["content"] != "aW1hZ2U=" || docs[0]["file_id"] == nil {
		return nil, domain.ErrEmbedding
	}
	m.files++
	return object{"embeddings": [][]float64{{0, 1}}}, nil
}

func TestSharedAttachmentIndex(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	key, ctx := c.key(), t.Context()
	ds := c.highQuality(key, "images")
	pgtest.Exec(t, c.Storage.PG, "UPDATE datasets SET is_multimodal=true WHERE id=$1", ds)
	v := c.vectors()
	model := &imageModel{}
	c.svc.Embedding = model
	u, err := c.svc.Files.Save(ctx, domain.Scope{Tenant: c.Tenant, Account: c.Account}, domain.FileInput{Name: "one.png", Media: "image/png", Data: []byte("image")}, false)
	if err != nil {
		t.Fatal(err)
	}
	var docs []string
	for _, name := range []string{"first", "second"} {
		doc := c.createText(key, ds, name, name, nil)
		docs = append(docs, doc)
		c.ingest()
		c.refresh()
		path := "/" + ds + "/documents/" + doc + "/segments"
		c.call(key, "POST", path, object{"segments": []object{{"content": "annotation", "attachment_ids": []string{u.ID}}}}, 200)
		c.refresh()
	}
	if model.files != 1 || len(v.rows) != 5 || v.rows[u.ID].Type != "image" {
		t.Fatal(model.files, v.rows)
	}
	for i, doc := range docs {
		c.call(key, "DELETE", "/"+ds+"/documents/"+doc, nil, 204)
		if err = c.svc.Refresh(ctx, c.claim("purge")); err != nil {
			t.Fatal(err)
		}
		if err = c.svc.CleanFiles(ctx, c.claim("files")); err != nil {
			t.Fatal(err)
		}
		_, present := v.rows[u.ID]
		_, err = c.svc.Files.Store.Upload(ctx, c.Tenant, u.ID)
		if present != (i == 0) || (err == nil) != present {
			t.Fatal(i, present, err)
		}
	}
	if len(v.rows) != 0 {
		t.Fatal(v.rows)
	}
}

func TestVectorInputSelection(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "qa vectors")
	v := c.vectors()
	c.svc.Models, c.svc.Generator = estimateModel{}, estimateModel{}
	c.createText(key, ds, "qa", "material", object{"doc_form": "qa_model"})
	c.ingest()
	c.refresh()
	if len(v.rows) != 2 || !slices.Equal(c.svc.Embedding.(*tinyVectors).texts, []string{"Question", "Second"}) {
		t.Fatal(v.rows)
	}
	ds = c.highQuality(key, "child vectors")
	v = c.vectors()
	doc := c.createText(key, ds, "docs", "red!blue", object{"doc_form": "hierarchical_model", "process_rule": object{
		"mode": "hierarchical", "rules": object{"pre_processing_rules": []object{}, "segmentation": object{"max_tokens": 90}, "subchunk_segmentation": object{"separator": "!", "max_tokens": 65}}}})
	c.ingest()
	j := c.claim("refresh")
	w, err := c.svc.Store.IndexWork(ctx, j)
	if err != nil || len(w.Segments) != 1 || len(w.Segments[0].Children) != 2 {
		t.Fatal(err, w)
	}
	if err = c.svc.Refresh(ctx, j); err != nil || !slices.Equal(c.svc.Embedding.(*tinyVectors).texts, []string{"red", "blue"}) {
		t.Fatal(err, v.rows)
	}
	path := "/" + ds + "/documents/" + doc + "/segments/" + w.Segments[0].ID
	c.call(key, "POST", path, object{"segment": object{"content": "cyan!gold", "regenerate_child_chunks": true, "summary": "colors"}}, 200)
	c.refresh()
	if len(v.rows) != 3 {
		t.Fatal(v.rows)
	}
	var summary bool
	for _, p := range v.rows {
		if p.Node == w.Segments[0].Node || p.Content == "blue" || p.Content == "red" {
			t.Fatal("old or parent point", p)
		}
		if p.Summary {
			summary = p.Content == "colors" && p.Original == w.Segments[0].ID
		}
	}
	if !summary {
		t.Fatal("summary not bound")
	}
}
