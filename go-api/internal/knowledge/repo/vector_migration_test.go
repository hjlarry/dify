package repo_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestVectorMigrationSnapshot(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := &repo.Store{Pool: db, VectorStore: "qdrant", VectorPrefix: "Prefix"}
	a := domain.Scope{Tenant: uuid.NewString(), Dataset: uuid.NewString(), Account: uuid.NewString()}
	binding, rule := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec(`INSERT INTO dataset_collection_bindings(id,provider_name,model_name,collection_name) VALUES($1,'p','m','Bound')`, binding)
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by,indexing_technique,index_struct,collection_binding_id) VALUES
 ($1,$2,'live',$3,'high_quality','{"type":"weaviate","vector_store":{"class_prefix":"Old"}}',$4),
 (gen_random_uuid(),$2,'basic',$3,'economy',NULL,NULL)`, a.Dataset, a.Tenant, a.Account, binding)
	exec(`INSERT INTO dataset_process_rules(id,dataset_id,mode,rules,created_by) VALUES($1,$2,'hierarchical','{"parent_mode":"full-doc"}',$3)`, rule, a.Dataset, a.Account)
	exec(`INSERT INTO documents(tenant_id,dataset_id,position,batch,name,data_source_type,created_from,created_by,enabled,archived,indexing_status,doc_form,dataset_process_rule_id)
 SELECT $1,$2,n,'b','doc','upload_file','api',$3,n<>2,n=3,CASE WHEN n=4 THEN 'error' ELSE 'completed' END,
 CASE WHEN n=5 THEN 'text_model' ELSE 'hierarchical_model' END,$4 FROM generate_series(1,5)n`, a.Tenant, a.Dataset, a.Account, rule)
	exec(`INSERT INTO document_segments(tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,created_by,enabled,status,index_node_id,index_node_hash)
 SELECT tenant_id,dataset_id,id,i,'body',4,2,0,created_by,i<=257,CASE WHEN i=259 THEN 'error' ELSE 'completed' END,gen_random_uuid()::text,'hash'
 FROM documents CROSS JOIN generate_series(1,259)i`)
	exec(`INSERT INTO child_chunks(tenant_id,dataset_id,document_id,segment_id,position,content,word_count,created_by,index_node_id,index_node_hash)
 SELECT tenant_id,dataset_id,document_id,id,1,'child',5,created_by,gen_random_uuid()::text,'childhash' FROM document_segments`)
	exec(`INSERT INTO child_chunks(tenant_id,dataset_id,document_id,segment_id,position,content,word_count,created_by,index_node_id)
 SELECT gen_random_uuid(),dataset_id,document_id,id,2,'wrong workspace',1,created_by,gen_random_uuid()::text FROM document_segments LIMIT 1`)
	page, err := s.VectorMigrationPage(ctx, "")
	if err != nil || len(page) != 1 || page[0].Dataset != a.Dataset {
		t.Fatal(page, err)
	}
	plan, err := s.VectorDestination(ctx, a)
	if err != nil || plan.Actor != a.Account || plan.Previous != "weaviate" || plan.Target.Collection != "Bound" || plan.Busy {
		t.Fatal(plan, err)
	}
	var sizes []int
	var children int
	stamp, err := s.WalkMigrationPoints(ctx, plan.Target, func(rows []domain.Point) error {
		sizes = append(sizes, len(rows))
		for _, p := range rows {
			if p.Content == "child" && p.Hash == "childhash" {
				children++
			}
		}
		return nil
	})
	if err != nil || children != 257 || !slices.Equal(sizes, []int{256, 256, 2, 256, 1}) {
		t.Fatal(err, sizes, children)
	}
	check := func(allowed, commit bool) {
		t.Helper()
		err := s.CheckVectorMigration(ctx, plan, stamp, commit)
		if allowed && err != nil || !allowed && !errors.Is(err, domain.ErrIndexChanged) {
			t.Fatal(allowed, commit, err)
		}
	}
	check(true, false)
	exec(`UPDATE document_segments SET content='changed'`)
	check(false, true)
	exec(`UPDATE document_segments SET content='body'`)
	exec(`UPDATE dataset_collection_bindings SET collection_name='Changed'`)
	check(false, false)
	exec(`UPDATE dataset_collection_bindings SET collection_name='Bound'`)
	exec(`INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind) VALUES($1,$2,'refresh')`, a.Tenant, a.Dataset)
	check(false, true)
	exec(`UPDATE go_knowledge_jobs SET completed_at=now()`)
	exec(`UPDATE datasets SET name='edited' WHERE id=$1`, a.Dataset)
	check(false, true)
	plan, err = s.VectorDestination(ctx, a)
	if err != nil || plan.Previous != "weaviate" {
		t.Fatal("premature cutover", plan, err)
	}
	check(true, true)
	check(false, true)
	current, err := s.Index(ctx, a.Tenant, a.Dataset)
	if err != nil || !current.Pinned || !current.SameStore(plan.Target) {
		t.Fatal(current, err)
	}
}

func TestVectorCollectionCasing(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	a := domain.Scope{Tenant: uuid.NewString(), Dataset: uuid.NewString(), Account: uuid.NewString()}
	pgtest.Exec(t, pool, `INSERT INTO datasets(id,tenant_id,name,created_by,indexing_technique) VALUES($1,$2,'new',$3,'high_quality')`, a.Dataset, a.Tenant, a.Account)
	store := &repo.Store{Pool: pool, VectorPrefix: "MixedCase"}
	name := "MixedCase_" + strings.ReplaceAll(a.Dataset, "-", "_") + "_Node"
	for _, backend := range []string{"pgvecto-rs", "chroma", "opensearch", "upstash", "tidb_vector", "oceanbase", "seekdb", "analyticdb", "myscale", "clickzetta", "baidu", "vikingdb", "tencent", "huawei_cloud", "weaviate", "tidb_on_qdrant"} {
		store.VectorStore = backend
		want := strings.ToLower(name)
		if backend == "weaviate" || backend == "tidb_on_qdrant" {
			want = name
		}
		index, err := store.Index(ctx, a.Tenant, a.Dataset)
		if err != nil || index.Collection != want || index.Pinned {
			t.Fatal(backend, index, err)
		}
		if backend != "tidb_on_qdrant" {
			plan, err := store.VectorDestination(ctx, a)
			if err != nil || plan.Target.Collection != want {
				t.Fatal(backend, plan, err)
			}
		}
	}
	pgtest.Exec(t, pool, `UPDATE datasets SET index_struct='{"type":"chroma","vector_store":{"class_prefix":"StoredName"}}' WHERE id=$1`, a.Dataset)
	index, err := store.Index(ctx, a.Tenant, a.Dataset)
	if err != nil || index.Backend != "chroma" || index.Collection != "StoredName" || !index.Pinned {
		t.Fatal(index, err)
	}
}

func TestLindormRouteAcrossConfigChange(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	a := domain.Scope{Tenant: uuid.NewString(), Dataset: uuid.NewString(), Account: uuid.NewString()}
	pgtest.Exec(t, db, `INSERT INTO datasets(id,tenant_id,name,created_by,indexing_technique) VALUES($1,$2,'new',$3,'high_quality')`, a.Dataset, a.Tenant, a.Account)
	store := repo.Store{Pool: db, VectorStore: "lindorm", Lindorm: domain.LindormLayout{Shared: true, Method: "hnsw", Distance: "l2"}}
	plan, err := store.VectorDestination(ctx, a)
	if err != nil || plan.Target.Lindorm != store.Lindorm {
		t.Fatal(plan, err)
	}
	stamp, err := store.WalkMigrationPoints(ctx, plan.Target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CheckVectorMigration(ctx, plan, stamp, true); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal("unresolved dimension", err)
	}
	plan.Target.Lindorm.Dimension = 768
	if err = store.CheckVectorMigration(ctx, plan, stamp, true); err != nil {
		t.Fatal(err)
	}
	store.Lindorm = domain.LindormLayout{Method: "flat", Distance: "innerproduct"}
	index, err := store.Index(ctx, a.Tenant, a.Dataset)
	if err != nil || !index.Pinned || !index.SameStore(plan.Target) {
		t.Fatal(index, err)
	}
	pgtest.Exec(t, db, `UPDATE datasets SET index_struct='{"type":"lindorm","vector_store":{"class_prefix":"Separate"}}' WHERE id=$1`, a.Dataset)
	store.Lindorm.Shared = true
	index, err = store.Index(ctx, a.Tenant, a.Dataset)
	if err != nil || index.Lindorm.Shared || index.Collection != "Separate" {
		t.Fatal(index, err)
	}
}
