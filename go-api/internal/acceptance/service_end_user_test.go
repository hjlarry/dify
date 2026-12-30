package acceptance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestServiceEndUser(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	app, key := d.publish(graphLLM)
	_, otherKey := d.publish(graphLLM)
	id, foreign := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `insert into end_users(id,tenant_id,app_id,type,external_user_id,name,is_anonymous,session_id,created_at,updated_at)values
 ($1,$2,$3,'service_api',null,'Tester',false,'alice','2026-01-02 03:04:05.120000','2026-01-02'),
 ($4,gen_random_uuid(),$3,'browser','someone',null,true,'bob',now(),now())`, id, d.Tenant, app, foreign)
	const path = "/v1/end-users/"
	v := d.json(key, "GET", path+id, nil, 200)
	if len(v) != 10 || v["id"] != id || v["tenant_id"] != d.Tenant || v["app_id"] != app || v["external_user_id"] != nil || v["type"] != "service_api" || v["session_id"] != "alice" || v["is_anonymous"] != false || v["name"] != "Tester" || v["created_at"] != "2026-01-02T03:04:05.120000" || v["updated_at"] != "2026-01-02T00:00:00" {
		t.Fatal(v)
	}
	for _, attempt := range [][2]string{{otherKey, id}, {key, foreign}, {key, uuid.NewString()}} {
		missing := d.json(attempt[0], "GET", path+attempt[1], nil, 404)
		if missing["code"] != "end_user_not_found" || missing["message"] != "End user not found." {
			t.Fatal(missing)
		}
	}
	d.json("invalid", "GET", path+id, nil, 401)
}
