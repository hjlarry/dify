package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: knowledge-spaces/inaccessible-knowledge-bases-do-not-shorten-a-page
// spec: knowledge-spaces/search-across-too-many-knowledge-bases
func TestKnowledgeSpaceDirectory(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	a, b, c, tag, app := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	x, y := uuid.NewString(), uuid.NewString()
	var calls, mode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var batch struct {
			IDs []string `json:"knowledgeSpaceIds"`
		}
		if r.Method != "POST" || r.URL.Path != "/internal/knowledge-spaces/product-summaries/batch" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || json.NewDecoder(r.Body).Decode(&batch) != nil || len(batch.IDs) == 0 || len(batch.IDs) > 100 {
			t.Error(r.Method, r.URL)
			w.WriteHeader(400)
			return
		}
		items := []object{}
		for _, id := range batch.IDs {
			name := "用户手册"
			if id == x {
				name = "Straße"
			} else if id != y && mode.Load() != 8 {
				t.Error("unexpected remote", id)
			}
			row := object{"knowledgeSpaceId": id, "name": name, "slug": "slug", "revision": 2, "modelProfile": object{"InnerType": false}}
			switch mode.Load() {
			case 1:
				if id == x {
					continue
				}
			case 2:
				row["knowledgeSpaceId"] = uuid.NewString()
			case 3:
				row["raw"] = "unexpected"
			case 4:
				row["documentCount"] = nil
			case 5:
				row["knowledge_space_id"] = id
			case 6:
				w.WriteHeader(503)
				return
			case 7:
				items = append(items, row)
			}
			items = append(items, row)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"items": items})
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	stop := d.start("api")
	d.Login()
	d.seedSpace(db, a, x)
	d.seedSpace(db, b, y)
	d.cutoverSpaces(db)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET created_at='2026-01-01 00:00:01.001',icon_background='#ABC123' WHERE id=$1`, a)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,created_at) VALUES($1,$2,$3,'SpacePending','2025-01-01')`, c, d.Tenant, d.Account)
	pgtest.Exec(t, db, `INSERT INTO tags(id,tenant_id,name,type,created_by) VALUES($1,$2,'标签','knowledge',$3)`, tag, d.Tenant, d.Account)
	pgtest.Exec(t, db, `INSERT INTO app_knowledge_fs_space_joins(tenant_id,control_space_id,app_id,join_type) VALUES($1,$2,$3,'agent')`, d.Tenant, a, app)
	root := "knowledge-fs/spaces"
	path := root + "/" + a
	d.JSON("PUT", path+"/tags", object{"tag_ids": []string{tag}}, 200)
	for _, q := range []string{"limit=0", "limit=101", "page=-1", "query=" + strings.Repeat("a", 256), "other=1", "creator_ids=", "tag_ids=t" + strings.Repeat("&tag_ids=t", 100)} {
		d.JSON("GET", root+"?"+q, nil, 400)
	}
	page := d.JSON("GET", root+"?limit=1", nil, 200)
	first := page["data"].([]any)[0].(object)
	if page["has_more"] != true || first["control_space_id"] != b || first["technical_status"] != "available" || calls.Load() != 1 {
		t.Fatal(page, calls.Load())
	}
	// Include private rows ahead of and between accessible entries. Neither
	// their positions nor their count may change page size or has_more.
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,visibility,created_at)
 VALUES(gen_random_uuid(),$1,gen_random_uuid(),'hidden-new','only_me','2099-01-01'),
       (gen_random_uuid(),$1,gen_random_uuid(),'hidden-middle','only_me','2025-06-01')`, d.Tenant)
	for i, want := range [][]string{{b, a}, {c}} {
		page = d.JSON("GET", root+"?limit=2&page="+strconv.Itoa(i+1), nil, 200)
		rows := page["data"].([]any)
		if page["has_more"] != (i == 0) || len(rows) != len(want) {
			t.Fatal(page)
		}
		for j, id := range want {
			if rows[j].(object)["control_space_id"] != id {
				t.Fatal(rows)
			}
		}
	}
	page = d.JSON("GET", root+"?creator_ids=none&creator_ids="+d.Account+"&tag_ids="+tag+"&query=%20STRASSE%20", nil, 200)
	if page["has_more"] != false || len(page["data"].([]any)) != 1 {
		t.Fatal(page)
	}
	item := page["data"].([]any)[0].(object)
	if item["control_space_id"] != a || item["created_at"] != "2026-01-01T00:00:01.001000Z" || item["linked_apps"] != float64(1) || len(item["tags"].([]any)) != 1 {
		t.Fatal(item)
	}
	detail := d.JSON("GET", path, nil, 200)
	summary := detail["technical_summary"].(object)
	if len(detail) != 11 || summary["document_count"] != float64(0) || summary["icon_background"] != "#ABC123" || summary["model_profile"].(object)["InnerType"] != false {
		t.Fatal(detail)
	}
	page = d.JSON("GET", root+"?query=pending", nil, 200)
	if got := page["data"].([]any)[0].(object); got["technical_status"] != "not_ready" || got["knowledge_space_id"] != nil {
		t.Fatal(got)
	}
	stop()
	d.start("api")
	for i := int32(1); i <= 7; i++ {
		mode.Store(i)
		if item := d.JSON("GET", path, nil, 200); item["technical_status"] != "unavailable" || item["technical_summary"] != nil {
			t.Fatal(i, item)
		}
		if result := d.JSON("GET", root+"?query=pending", nil, 503); result["code"] != "knowledge_fs_upstream_unavailable" {
			t.Fatal(i, result)
		}
	}
	mode.Store(0)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET state='deleting' WHERE id=$1`, a)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=gen_random_uuid() WHERE id=$1`, b)
	before := calls.Load()
	d.JSON("GET", root+"/"+b, nil, 404)
	d.JSON("GET", root+"/other", nil, 404)
	if page := d.JSON("GET", root, nil, 200); len(page["data"].([]any)) != 1 || calls.Load() != before {
		t.Fatal(page, calls.Load())
	}

	// A search must evaluate the whole authorized set even for a one-row page.
	mode.Store(8)
	pgtest.Exec(t, db, `WITH added AS (
       INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
       SELECT gen_random_uuid(),$1,$2,'candidate-'||n,gen_random_uuid(),'active'
       FROM generate_series(1,407) AS n RETURNING id,tenant_id
    ) INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence)
    SELECT gen_random_uuid(),tenant_id,id,3,5,7,2,0 FROM added`, d.Tenant, d.Account)
	page = d.JSON("GET", root+"?query=slug&limit=1&page=407", nil, 200)
	if page["has_more"] != false || len(page["data"].([]any)) != 1 || calls.Load() != before+5 {
		t.Fatal(page, calls.Load())
	}
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key)
      SELECT gen_random_uuid(),$1,$2,'inactive-'||n FROM generate_series(1,593) AS n`, d.Tenant, d.Account)
	if got := d.JSON("GET", root+"?query=slug", nil, 503); got["code"] != "knowledge_fs_operation_unavailable" || calls.Load() != before+5 {
		t.Fatal(got, calls.Load())
	}
}
