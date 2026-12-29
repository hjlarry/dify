package transport_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const logPath = "/workspaces/current/log-exports/results"

func TestRecoverLogExports(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	client := f.store.Cache
	f.store.Prefix = "old"
	query := "?account_id=" + f.account + "&workspace_id=" + f.tenant
	index := "old:log_export_results:{" + f.tenant + "}:" + f.account
	f.call("GET", logPath, "", 400)
	f.call("GET", logPath+query+"&offset=-1", "", 400)
	f.call("GET", logPath+strings.Replace(query, f.account, uuid.NewString(), 1), "", 403)
	f.call("GET", logPath+strings.Replace(query, f.tenant, uuid.NewString(), 1), "", 403)
	get := func(offset string) map[string]any { return f.call("GET", logPath+query+offset, "", 200) }
	if doc := get(""); doc["has_active"] != false || len(doc["results"].([]any)) != 0 || doc["next_offset"] != nil {
		t.Fatal(doc)
	}
	app, other := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES
 ($1,$2,'Flow','workflow',true,true),($3,gen_random_uuid(),'other','workflow',true,true)`, app, f.tenant, other)
	now := time.Now().UTC().Truncate(time.Second)
	add := func(target, requester, status string, life time.Duration, score float64) string {
		t.Helper()
		id := uuid.NewString()
		key := "workflow_log_export:{" + f.tenant + "}:" + target + ":" + id
		raw, err := json.Marshal(map[string]any{"app_id": target, "task_id": id, "tenant_id": f.tenant,
			"requested_by": requester, "status": status, "expires_at": now.Add(life), "storage_key": "private",
			"filters": map[string]any{"created_at_after": "2025-02-03T12:25:30", "created_at_before": nil, "keyword": "private"}})
		if err != nil {
			t.Fatal(err)
		}
		if err = client.Set(ctx, "old:"+key, raw, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err = client.ZAdd(ctx, index, redis.Z{Member: key, Score: score}).Err(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	active := add(app, f.account, "processing", 0, math.Inf(1))
	// A legacy worker finished before it could repair the +inf index score.
	ready := add(app, f.account, "ready", 7*24*time.Hour, math.Inf(1))
	stamp := float64(now.UnixMilli())
	add(app, f.account, "failed", -time.Hour, stamp-1)
	add(app, uuid.NewString(), "ready", time.Hour, stamp)
	add(other, f.account, "ready", time.Hour, stamp)
	doc := get("")
	data := doc["results"].([]any)
	if doc["has_active"] != true || len(data) != 1 {
		t.Fatal(doc)
	}
	first := data[0].(map[string]any)
	if len(first) != 8 || first["app_name"] != "Flow" || first["task_id"] != ready || first["start"] != "2025-02-03T12:25:30Z" || first["end"] != nil || first["status"] != "ready" {
		t.Fatal(first)
	}
	for _, id := range []string{ready, active} {
		f.call("DELETE", logPath+"/workflow/"+app+"/"+id+query, "", 204)
	}
	if doc = get(""); len(doc["results"].([]any)) != 0 || doc["has_active"] != true {
		t.Fatal(doc)
	}
	if client.Exists(ctx, "old:workflow_log_export:{"+f.tenant+"}:"+app+":"+ready).Val() != 1 {
		t.Fatal("dismiss destroyed download")
	}
	if err := client.Del(ctx, index).Err(); err != nil {
		t.Fatal(err)
	}
	for i := range 22 {
		life := time.Hour
		if i == 4 {
			life = -time.Hour
		}
		add(app, f.account, "failed", life, stamp+float64(i))
	}
	if doc = get(""); len(doc["results"].([]any)) != 19 || doc["next_offset"] != float64(19) || doc["has_active"] != false {
		t.Fatal(doc["next_offset"], len(doc["results"].([]any)))
	}
	if doc = get("&offset=19"); len(doc["results"].([]any)) != 2 || doc["next_offset"] != nil {
		t.Fatal(doc)
	}
	pgtest.Exec(t, f.db, `UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1`, f.account)
	if doc = get(""); len(doc["results"].([]any)) != 0 {
		t.Fatal("unprivileged access")
	}
	f.call("DELETE", logPath+"/workflow/"+app+"/"+active+query, "", 403)
}
