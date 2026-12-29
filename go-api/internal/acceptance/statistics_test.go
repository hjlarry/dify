package acceptance_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleStatistics(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	create := func(mode string) string {
		t.Helper()
		return d.JSON("POST", "apps", object{"mode": mode, "name": mode}, 201)["id"].(string)
	}
	chat, wf := create("chat"), create("workflow")
	exec(`UPDATE accounts SET timezone='Asia/Shanghai' WHERE id=$1`, d.Account)
	first, second, u, v := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,created_at)
 VALUES ($1,$3,'chat','one','{}','normal','api','2026-01-01 16:00'),($2,$3,'chat','two','{}','normal','api','2026-01-02 10:00')`, first, second, chat)
	msg := uuid.NewString()
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,invoke_from,from_end_user_id,message_tokens,answer_tokens,provider_response_latency,total_price)
 SELECT m.id,$1,m.conv,'{}','','[]',0,'',0,'USD','api',m.stamp::timestamp,m.origin,m.actor,1,3,m.elapsed,m.price
 FROM (VALUES ($6::uuid,$2::uuid,'2026-01-01 16:00','web-app',$4::uuid,1,0.05),
 (gen_random_uuid(),$2,'2026-01-01 17:00','service-api',$4,2,0.1),
 (gen_random_uuid(),$3::uuid,'2026-01-02 10:01','explore',$5::uuid,1,null),
 (gen_random_uuid(),$3,'2026-01-02 10:02','debugger',$5,1,9.9),
 (gen_random_uuid(),$3,'2026-01-02 10:03',null,$5,1,3),
 (gen_random_uuid(),$2,'2026-01-02 16:00','web-app',$4,0,null),
 (gen_random_uuid(),$2,'2026-01-02 16:01','web-app',$4,0,null)
 ) m(id,conv,stamp,origin,actor,elapsed,price)`, chat, first, second, u, v, msg)
	exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating) VALUES($1,$2,$3,'user','like'),($1,$2,$3,'admin','dislike')`, chat, first, msg)
	exec(`INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,total_tokens,created_at)
 SELECT $1,$2,gen_random_uuid(),'workflow',origin,'release','succeeded','end_user',actor,7,'2026-01-01 18:00'
 FROM (VALUES ('app-run',$3::uuid),('app-run',$3),('app-run',$4::uuid),('debugging',$3),('webhook',$4)) r(origin,actor)`, d.Tenant, wf, u, v)
	base := "apps/" + chat + "/statistics/"
	flow := "apps/" + wf + "/workflow/statistics/"
	date := "?start=2026-01-02+00:00&end=2026-01-03+00:00"
	check := func(url string, want object) {
		t.Helper()
		data := d.JSON("GET", url, nil, 200)["data"].([]any)
		if want == nil {
			if len(data) != 0 {
				t.Fatal(url, data)
			}
			return
		}
		if len(data) != 1 || !reflect.DeepEqual(data[0], want) {
			t.Fatalf("%s\n%#v want %#v", url, data, want)
		}
	}
	for url, want := range map[string]object{
		base + "daily-messages":               {"message_count": 3.0},
		base + "daily-conversations":          {"conversation_count": 2.0},
		base + "daily-end-users":              {"terminal_count": 2.0},
		base + "token-costs":                  {"token_count": 12.0, "total_price": "0.1500000", "currency": "USD"},
		base + "tokens-per-second":            {"tps": 2.25},
		base + "average-session-interactions": {"interactions": 2.5},
		base + "user-satisfaction-rate":       {"rate": 333.33},
		flow + "daily-conversations":          {"runs": 3.0},
		flow + "daily-terminals":              {"terminal_count": 2.0},
		flow + "token-costs":                  {"token_count": 21.0},
		flow + "average-app-interactions":     {"interactions": 1.5},
	} {
		want["date"] = "2026-01-02"
		check(url+date, want)
	}
	check(base+"token-costs?start=2026-01-03+00:00", object{"date": "2026-01-03", "token_count": 8.0, "total_price": nil, "currency": "USD"})
	check(base+"tokens-per-second?start=2026-01-03+00:00", object{"date": "2026-01-03", "tps": 0.0})
	check(base+"daily-messages?start=2026-01-03+00:00&end=2026-01-03+00:00", nil)
	check(flow+"token-costs?end=", object{"date": "2026-01-02", "token_count": 21.0})
	for url, code := range map[string]int{
		base + "average-response-time?start=bad":                                     404,
		fmt.Sprintf("apps/%s/statistics/average-session-interactions?end=bad", wf):   404,
		fmt.Sprintf("apps/%s/workflow/statistics/average-app-interactions", chat):    404,
		fmt.Sprintf("apps/%s/statistics/daily-messages?start=bad", uuid.NewString()): 404,
		base + "daily-end-users?start=bad":                                           400,
		flow + "daily-conversations?start=2026-01-03+00:00&end=2026-01-02+01:00":     400,
	} {
		v := d.JSON("GET", url, nil, code)
		if code == 404 && v["code"] != "app_not_found" || code == 400 && v["code"] != "invalid_param" {
			t.Fatal(url, v)
		}
	}
	// Only the historical response-time chart admits this archived application mode.
	exec(`UPDATE apps SET mode='completion' WHERE id=$1`, chat)
	check(base+"average-response-time"+date, object{"date": "2026-01-02", "latency": 1333.3333})
}
