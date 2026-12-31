package knowledge_test

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type vectorQuota struct {
	uploadPlan
	usage commercial.Quota
}

func (p vectorQuota) VectorSpace(context.Context, string, bool) (commercial.Quota, error) {
	return p.usage, nil
}

type tinyVectors struct {
	texts []string
}

func (*tinyVectors) Schema(context.Context, provider.Model) (object, error) {
	return object{"model_properties": object{"max_chunks": 32}}, nil
}
func (p *tinyVectors) Embed(ctx context.Context, m provider.Model, texts []string, kind string) (object, error) {
	p.texts = append(p.texts, texts...)
	vectors := make([][]float64, len(texts))
	for i := range texts {
		vectors[i] = []float64{3, 4}
	}
	return object{"embeddings": vectors}, nil
}
func (*tinyVectors) EmbedFiles(context.Context, provider.Model, []object, string) (object, error) {
	return nil, domain.ErrEmbedding
}

func TestIngestSourceForms(t *testing.T) {
	for _, tc := range []struct {
		form, text              string
		rule                    object
		want, answers, children []string
		tokens                  int
	}{
		{"text_model", "甲   乙!!second", customRule(), []string{"甲 乙", "second"}, nil, nil, 0},
		{"qa_model", "doc!!another", customRule(), []string{"Question", "Second", "Question", "Second"}, []string{"First", "Other", "First", "Other"}, nil, 28},
		{"hierarchical_model", "甲。乙。丙", object{"mode": "hierarchical", "rules": object{"parent_mode": "full-doc", "segmentation": object{"max_tokens": 80}, "pre_processing_rules": []object{}, "subchunk_segmentation": object{"separator": "。", "max_tokens": 50}}}, []string{"甲。乙。丙"}, nil, []string{"甲", "乙", "丙"}, 5},
	} {
		t.Run(tc.form, func(t *testing.T) {
			c := setup(t)
			ctx, key := t.Context(), c.key()
			var ds string
			if tc.form == "text_model" {
				ds = c.economy(key, tc.form)
			} else {
				ds = c.highQuality(key, tc.form)
			}
			c.svc.Models, c.svc.Generator = estimateModel{}, estimateModel{}
			doc := c.createText(key, ds, "doc", tc.text, object{"doc_form": tc.form, "process_rule": tc.rule})
			j := c.claim("ingest")
			if err := c.svc.Ingest(ctx, j); err != nil {
				t.Fatal(err)
			}
			if d := c.readSource(j); d.Status != "indexing" {
				t.Fatal(d.Status)
			}
			var texts, answers, children []string
			var tokens int
			if err := c.Storage.PG.QueryRow(ctx, `SELECT array_agg(content ORDER BY position),array_agg(answer ORDER BY position) FILTER (WHERE answer IS NOT NULL),sum(tokens),
              (SELECT array_agg(content ORDER BY position) FROM child_chunks WHERE document_id=$1)
              FROM document_segments WHERE document_id=$1`, doc).Scan(&texts, &answers, &tokens, &children); err != nil || !reflect.DeepEqual(texts, tc.want) || !reflect.DeepEqual(answers, tc.answers) || tokens != tc.tokens || !reflect.DeepEqual(children, tc.children) {
				t.Fatal(err, texts, answers, tokens, children)
			}
			if job := c.claim("refresh"); job.Document != doc || job.ID != j.ID {
				t.Fatal(job)
			}
		})
	}
}

func TestIngestionVectorAdmission(t *testing.T) {
	t.Setenv("VECTOR_STORE", "tidb_on_qdrant")
	c := setup(t)
	ctx := t.Context()
	key := c.key()
	ds := c.highQuality(key, "quota")
	doc := c.createText(key, ds, "doc", "one!!two", object{"process_rule": customRule()})
	j := c.claim("ingest")
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO document_segments (tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,created_by,status) VALUES ($1,$2,$3,1,'before',6,1,0,$4,'re_segment')`, c.Tenant, ds, doc, c.Account)
	p := &tinyVectors{}
	s := c.svc
	s.Embedding = p
	s.Auth.Config.Edition = "CLOUD"
	s.Auth.SaaS = vectorQuota{usage: commercial.Quota{UsageUnknown: true}}
	if err := s.Ingest(ctx, j); !errors.Is(err, domain.ErrVectorUsage) || len(p.texts) != 0 {
		t.Fatal(err, p.texts)
	}
	s.Auth.SaaS = vectorQuota{usage: commercial.Quota{Size: 25600, Limit: 20000}}
	var limit domain.VectorLimit
	if err := s.Ingest(ctx, j); !errors.As(err, &limit) || limit.Estimated != 25601 || limit.Limit != 20000 {
		t.Fatal(err)
	}
	var content string
	if err := c.Storage.PG.QueryRow(ctx, "SELECT content FROM document_segments WHERE document_id=$1", doc).Scan(&content); err != nil || content != "before" {
		t.Fatal(err, content)
	}
	s.Auth.SaaS = vectorQuota{usage: commercial.Quota{Size: 1, Limit: 20000}}
	if err := s.Ingest(ctx, j); err != nil || !reflect.DeepEqual(p.texts, []string{"one"}) || c.readSource(j).Status != "indexing" {
		t.Fatal(err, p.texts)
	}
}

type syncPage struct {
	version string
	reads   int
	err     error
}

func (p *syncPage) LastEdited(context.Context, string, string, string) (string, error) {
	return p.version, p.err
}
func (p *syncPage) Extract(context.Context, string, string, string) (string, error) {
	p.reads++
	return "refreshed", nil
}

func TestIngestNotionPreflight(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	p := &syncPage{version: "old"}
	c.svc.Notion, c.svc.Vault = p, sourceVault{}
	cred := c.addSourceCredential("notion_datasource", c.Account, "only_me", `{"integration_secret":"private"}`, true)
	out := c.JSON("POST", "datasets/init", object{"indexing_technique": "economy", "data_source": notionSource(cred, uuid.NewString())}, 200)
	j := c.claim("ingest")
	c.indexed(j.Document)
	if err := c.svc.Ingest(ctx, j); err != nil {
		t.Fatal(err)
	}
	if out["dataset"].(object)["id"] != j.Dataset {
		t.Fatal(j.Dataset)
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE documents SET data_source_info=(data_source_info::jsonb||'{"last_edited_time":"old"}'::jsonb)::text WHERE id=$1`, j.Document)
	run := func() domain.IndexSource {
		t.Helper()
		c.JSON("GET", "datasets/"+j.Dataset+"/documents/"+j.Document+"/notion/sync", nil, 200)
		next := c.claim("ingest")
		if !c.readSource(next).CanRestoreNotion() {
			t.Fatal("preflight did not preserve prior index")
		}
		if err := c.svc.Ingest(ctx, next); err != nil {
			t.Fatal(err)
		}
		return c.readSource(j)
	}
	for _, e := range []error{errors.New("upstream unavailable"), nil} {
		p.err = e
		d := run()
		if d.Status != "completed" || !d.Completed || d.Source.Info[domain.NotionRecoverable] != nil || p.reads != 0 {
			t.Fatal(d.Status, p.reads)
		}
	}
	p.version = "new"
	d := run()
	if d.Status != "indexing" || d.Completed || d.Source.Info["last_edited_time"] != "old" || d.Source.Info[domain.NotionPending] != "new" || p.reads != 1 {
		t.Fatal(d.Status, p.reads)
	}
}
