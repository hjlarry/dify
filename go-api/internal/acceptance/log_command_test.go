package acceptance_test

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOperatorLogExport(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, account, user := uuid.NewString(), uuid.NewString(), uuid.NewString()
	create := func(mode string) string {
		id := uuid.NewString()
		pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES ($1,$2,'App',$3,true,true)", id, tenant, mode)
		return id
	}
	flow, chat, runtime := create("workflow"), create("chat"), create("agent")
	agent := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id) VALUES ($1,$2,'Export','','','roster','agent_app',$3)`, agent, tenant, runtime)
	pgtest.Exec(t, db, `WITH runs AS (
  INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at,inputs,outputs)
  SELECT $1,$2,gen_random_uuid(),'workflow','app-run','published','succeeded','end_user',$3,stamp,'{"input":"雪"}','{"result":"exported"}'
  FROM (VALUES ('2025-02-01'::timestamp),('2025-02-01 23:59:59.999999'::timestamp),('2025-02-02'::timestamp)) v(stamp) RETURNING *)
  INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by,created_at)
  SELECT tenant_id,app_id,workflow_id,id,'service-api',created_by_role,created_by,created_at FROM runs`, tenant, flow, user)
	for _, app := range []string{chat, runtime} {
		pgtest.Exec(t, db, `WITH conv AS (
   INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,from_account_id,created_at,updated_at,invoke_from)
   SELECT id,mode,'Example','{}','normal','console',$2,stamp,'2025-03-01','service-api' FROM apps
   CROSS JOIN (VALUES ('2025-02-01'::timestamp),('2025-02-02'::timestamp)) v(stamp) WHERE id=$1 RETURNING *)
   INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,invoke_from,status)
   SELECT app_id,id,'{}','private-query','[]',0,'answer',0,'USD','console',created_at,'service-api','normal' FROM conv`, app, account)
	}
	export := func(kind, id, file string, n int, more ...string) []byte {
		t.Helper()
		args := []string{"export-app-logs", kind, id, "--start-from", "2025-02-01", "--end-before", "2025-02-02", "--filename", file}
		output := d.run("worker", append(args, more...)...)
		if strings.Contains(output, "private-query") {
			t.Fatal("message in operator log")
		}
		root := d.dir
		if slices.Contains(more, "--use-cloud-storage") {
			root = filepath.Join(root, "storage")
		}
		file = filepath.Join(root, file+".csv")
		body, err := os.ReadFile(file)
		if err != nil || !bytes.HasPrefix(body, []byte("\ufeff")) {
			t.Fatal(file, output, err)
		}
		records, err := csv.NewReader(bytes.NewReader(body[3:])).ReadAll()
		if err != nil || len(records) != n+1 {
			t.Fatalf("%s rows=%d expected=%d: %v %s", kind, len(records)-1, n, err, output)
		}
		return body
	}
	out := export("--app-id", flow, "nested/workflow", 2, "--end-user-id", uuid.NewString(), "--end-user-id", user)
	if !bytes.Contains(out, []byte("exported")) {
		t.Fatal("workflow output missing")
	}
	export("--app-id", flow, "not-matching", 0, "--account-id", account)
	export("--app-id", chat, "chat", 1, "--account-id", account)
	local := export("--app-id", runtime, "local", 1)
	remote := export("--agent-id", agent, "nested/agent", 1, "--use-cloud-storage")
	if !bytes.Equal(local, remote) || !bytes.Contains(local, []byte("private-query")) {
		t.Fatal("Agent exports differ")
	}
}
