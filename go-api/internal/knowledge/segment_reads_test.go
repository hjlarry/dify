package knowledge_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"strings"
	"testing"
)

func TestSegmentViewsAndOwnerChain(t *testing.T) {
	c := setup(t)
	db, key := c.Storage.PG, c.key()
	ds := c.economy(key, "segment reads")
	doc, other := c.createText(key, ds, "doc", "text", nil), c.createText(key, ds, "other", "text", nil)
	a, b, ch, att := uuid.NewString(), uuid.NewString(), uuid.NewString(), upload(t, c, "one.txt", "test")
	pgtest.Exec(t, db, `INSERT INTO document_segments(id,tenant_id,dataset_id,document_id,position,content,word_count,tokens,keywords,hit_count,status,created_by,enabled)
 VALUES($1,$3,$4,$5,2,'second',6,2,'["Alpha%beta"]',7,'completed',$6,true),
 ($2,$3,$4,$5,1,$7,4,1,NULL,0,'error',$6,false)`, a, b, c.Tenant, ds, doc, c.Account, "link /files/"+att+"/file-preview?sign=old")
	pgtest.Exec(t, db, `INSERT INTO child_chunks(id,tenant_id,dataset_id,document_id,segment_id,position,content,word_count,type,created_by) VALUES($1,$2,$3,$4,$5,1,'small',5,'automatic',$6)`, ch, c.Tenant, ds, doc, a, c.Account)
	pgtest.Exec(t, db, `INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id) VALUES(uuid_generate_v4(),$1,$2,$3,$4,$5)`, c.Tenant, ds, doc, a, att)
	root := "/" + ds + "/documents/" + doc + "/segments"
	page := c.call(key, "GET", root+"?limit=1", nil, 200)
	if page["has_more"] != true || page["doc_form"] != "text_model" || page["total"] != 2.0 {
		t.Fatal(page)
	}
	row := page["data"].([]any)[0].(object)
	if row["id"] != b || !strings.Contains(row["sign_content"].(string), "?timestamp=") {
		t.Fatal(row)
	}
	for _, query := range []string{"keyword=%25", "keyword=Sec", "enabled=true", "status=completed&status=waiting", "hit_count_gte=7"} {
		got := c.JSON("GET", "datasets"+root+"?"+query, nil, 200)
		if got["total"] != 1.0 || got["total_pages"] != 1.0 || got["data"].([]any)[0].(object)["id"] != a {
			t.Fatal(query, got)
		}
	}
	detail := c.call(key, "GET", root+"/"+a, nil, 200)["data"].(object)
	if detail["child_chunks"].([]any)[0].(object)["id"] != ch || !strings.Contains(detail["attachments"].([]any)[0].(object)["source_url"].(string), "/image-preview?timestamp=") {
		t.Fatal(detail)
	}
	children := c.call(key, "GET", root+"/"+a+"/child_chunks?keyword=small", nil, 200)
	if children["total"] != 1.0 || children["data"].([]any)[0].(object)["content"] != "small" {
		t.Fatal(children)
	}
	wrong := "/" + ds + "/documents/" + other + "/segments/" + a
	c.call(key, "GET", wrong, nil, 404)
	c.JSON("GET", "datasets"+wrong+"/child_chunks", nil, 404)
}
