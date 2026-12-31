package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) legacyUpload(tenant, key string) string {
	d.T.Helper()
	id := uuid.NewString()
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES($1,$2,'local',$3,'file.txt',3,'txt',gen_random_uuid())`, id, tenant, key)
	return id
}

func TestFileUsageCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, app, tool := uuid.NewString(), uuid.NewString(), uuid.NewString()
	id := d.legacyUpload(tenant, "docs/report.txt")
	pgtest.Exec(t, db, `INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size)
 VALUES($1,gen_random_uuid(),$2,'report.txt','text/plain','tool',1)`, tool, tenant)
	pgtest.Exec(t, db, `INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by,upload_file_id)
 VALUES(gen_random_uuid(),'text','local_file','account',gen_random_uuid(),$1)`, id)
	pgtest.Exec(t, db, `INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id)
 VALUES(gen_random_uuid(),$1,gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),$2)`, tenant, id)
	pgtest.Exec(t, db, `INSERT INTO documents(tenant_id,dataset_id,"position",data_source_type,batch,name,created_from,created_by,data_source_info)
 VALUES($1,gen_random_uuid(),1,'upload_file','1','test','web',gen_random_uuid(),$2)`, tenant, id)
	pgtest.Exec(t, db, `INSERT INTO document_segments(tenant_id,dataset_id,document_id,"position",content,word_count,tokens,hit_count,created_by)
 VALUES($1,gen_random_uuid(),gen_random_uuid(),1,$2,1,1,0,gen_random_uuid())`, tenant, id+" "+tool+" "+id+" "+uuid.NewString())
	pgtest.Exec(t, db, `INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 VALUES($1,gen_random_uuid(),json_build_object('file',$2::text),'',json_build_array($3::text),0,$2::text,0,'USD','api')`, app, id, tool)
	pgtest.Exec(t, db, `INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,triggered_from,"index",node_id,node_type,title,status,created_by_role,created_by,inputs,process_data,outputs)
 VALUES($1,$2,gen_random_uuid(),'workflow-run',1,'x','start','test','succeeded','account',gen_random_uuid(),$3,$3,$3)`, tenant, app, id)
	pgtest.Exec(t, db, `INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,introduction,system_instruction)
 VALUES($1,'chat','test','{}','normal','api',$2,$2)`, app, id)
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,avatar) VALUES('Avatar','a@b.test',$1)`, tool)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,icon) VALUES($1,$2,'test','chat',true,true,$3)`, app, tenant, id)
	pgtest.Exec(t, db, `INSERT INTO sites(app_id,title,default_language,customize_token_strategy,custom_disclaimer,icon)
 VALUES($1,'test','en-US','allow','',$2)`, app, id)

	query := func(total, count int, args ...string) []map[string]string {
		t.Helper()
		out := d.run("worker", append([]string{"file-usage", "--json"}, args...)...)
		var got struct {
			Total  int
			Usages []map[string]string
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.Total != total || len(got.Usages) != count || got.Usages == nil {
			t.Fatal(err, out)
		}
		return got.Usages
	}
	all := query(17, 17)
	if all[0]["src"] != "message_files.upload_file_id" || all[16]["src"] != "messages.message" {
		t.Fatal(all)
	}
	page := query(17, 1, "--offset", "4", "--limit", "1")
	if page[0]["file_id"] != tool || page[0]["key"] != "tool_files:report.txt" || uuid.Validate(page[0]["record_id"]) != nil {
		t.Fatal(page)
	}
	query(17, 0, "--limit", "0")
	query(17, 0, "--offset", "18")
	query(14, 14, "--file-id", id)
	query(3, 3, "--file-id", tool)
	query(2, 2, "--src", "%.icon")
	query(3, 3, "--src", "messages.%")
	query(17, 17, "--key", "report.txt")
	query(0, 0, "--key", "docs/report.txt", "--file-id", tool)
	for _, flag := range []string{"--key", "--file-id"} {
		out := d.run("worker", "file-usage", "--json", flag, "not-found")
		var got map[string]string
		if json.Unmarshal([]byte(out), &got) != nil || !strings.Contains(got["error"], "not found in base tables") {
			t.Fatal(out)
		}
	}
	out := d.run("worker", "file-usage", "--src", "apps.icon", "--limit", "1")
	if !strings.Contains(out, "Found 1 file usages") || !strings.Contains(out, "upload_files:docs/report.txt") || !strings.Contains(out, app) {
		t.Fatal(out)
	}
}
