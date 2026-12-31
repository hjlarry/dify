package acceptance_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestExternalSSOAppDiscovery(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	tenant, other, one, two, hidden := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name) VALUES ($1,'A'),($2,'B')", tenant, other)
	pgtest.Exec(t, pg, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
 ($1,$4,'One','chat',true,true),($2,$5,'Two','chat',true,true),($3,$4,'Disabled','chat',true,false)`, one, two, hidden, tenant, other)
	token := "dfoe_" + uuid.NewString()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	pgtest.Exec(t, pg, `INSERT INTO oauth_access_tokens(id,subject_email,subject_issuer,client_id,device_label,prefix,token_hash,created_at,expires_at)
 VALUES(gen_random_uuid(),'user@example.test','issuer','difyctl','external','dfoe_',$1,'2024-03-01',now()+interval '1 day')`, digest)
	path := openPrefix + "/apps"
	stop := d.start("api")
	if e := d.json(token, "GET", path, nil, 403); e["message"] != "external_sso_requires_ee" {
		t.Fatal(e)
	}
	stop()
	var mode atomic.Int32
	var calls atomic.Int32
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "isolated" || r.Header.Get("Authorization") != "" {
			t.Error("enterprise header mismatch")
		}
		switch r.URL.Path {
		case "/inner/api/info":
			_, _ = fmt.Fprint(w, `{"License":{"status":"active"}}`)
		case "/inner/api/sso/app/last-update-time":
			switch mode.Load() {
			case 1:
				_, _ = fmt.Fprint(w, `"2024-03-01T00:00:00.000001Z"`)
			case 2:
				w.WriteHeader(503)
			default:
				_, _ = fmt.Fprint(w, `"2024-03-01T00:00:00Z"`)
			}
		case "/inner/api/webapp/access-mode/id":
			switch r.URL.Query().Get("appId") {
			case one:
				_, _ = fmt.Fprint(w, `{"accessMode":"sso_verified"}`)
			case two:
				_, _ = fmt.Fprint(w, `{"accessMode":"private"}`)
			default:
				t.Error("policy queried for disabled app")
				w.WriteHeader(500)
			}
		case "/inner/api/webapp/externally-accessible-apps":
			calls.Add(1)
			if mode.Load() == 3 {
				w.WriteHeader(502)
				return
			}
			data := []object{{"appId": two, "tenantId": other}, {"appId": one, "tenantId": other}, {"appId": hidden, "tenantId": tenant}, {"appId": one, "tenantId": tenant}}
			_ = json.NewEncoder(w).Encode(object{"total": 4, "data": data})
		default:
			t.Error("unexpected enterprise request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer ee.Close()
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=isolated")
	d.start("api")
	d.json(token, "GET", openPrefix+"/account", nil, 403)
	d.json(token, "GET", path+"?workspace_id="+tenant, nil, 404)
	list := d.json(token, "GET", path, nil, 200)
	rows := list["data"].([]any)
	if list["total"] != float64(4) || len(rows) != 2 || rows[0].(object)["id"] != two || rows[1].(object)["id"] != one {
		t.Fatal(list)
	}
	out := d.json(token, "GET", path+"/"+one+"?fields=info", nil, 200)
	if len(out["hints"].([]any)) != 0 || out["info"].(object)["id"] != one {
		t.Fatal(out)
	}
	if denied := d.json(token, "GET", path+"/"+two, nil, 403); denied["message"] != "subject_not_allowed_for_access_mode" {
		t.Fatal(denied)
	}
	off := d.json(token, "GET", path+"/"+hidden, nil, 403)
	if off["code"] != "service_api_disabled" || off["hints"].([]any)[0].(object)["op"] != "set.service_api" {
		t.Fatal(off)
	}
	mode.Store(1)
	d.json(token, "GET", path, nil, 401)
	mode.Store(2)
	d.json(token, "GET", path, nil, 503)
	if calls.Load() != 1 {
		t.Fatal("consulted the application list after failed SSO authorization")
	}
	mode.Store(3)
	d.json(token, "GET", path, nil, 503)
}

func TestEnterpriseWebAccess(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	pat := d.settingsToken()
	app, agent := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api)
      VALUES($1,$3,'Workflow','workflow',false,false),($2,$3,'Agent','agent',false,false)`, app, agent, d.Tenant)
	path := "apps/" + app + "/webapp-access"
	open := openPrefix + "/" + path
	if out := d.json(pat, "GET", open, nil, 403); out["code"] != "webapp_access_requires_ee" {
		t.Fatal(out)
	}
	d.JSON("GET", path+"/subjects", nil, 404)
	stop()
	var writes atomic.Int32
	var broken atomic.Bool
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "isolated" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("enterprise credentials")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/info":
			_, _ = fmt.Fprint(w, `{"License":{"status":"active"}}`)
		case "GET /inner/api/webapp/access-mode/id":
			if broken.Load() {
				w.WriteHeader(503)
				return
			}
			_, _ = fmt.Fprint(w, `{"accessMode":"private_all"}`)
		case "GET /inner/api/webapp/subjects":
			if r.URL.Query().Get("appId") != app || broken.Load() {
				w.WriteHeader(503)
				return
			}
			_, _ = fmt.Fprint(w, `{"groups":[{"id":"a","name":"Ops","groupSize":3}],"members":[],"more":"hidden"}`)
		case "POST /inner/api/webapp/access-mode":
			var body object
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["appId"] != app && body["appId"] != agent || body["accessMode"] == "public" {
				t.Error("bad request")
			}
			writes.Add(1)
			_, _ = fmt.Fprint(w, `{"message":"success"}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer ee.Close()
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "WEBAPP_PUBLIC_ACCESS_ENABLED=false", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=isolated")
	d.start("api")
	for _, p := range []string{open, openPrefix + "/apps/" + agent + "/webapp-access/agent"} {
		if get := d.json(pat, "GET", p, nil, 200); get["access_mode"] != "private_all" {
			t.Fatal(get)
		}
		d.json(pat, "PUT", p, object{"access_mode": "private", "member_ids": []any{}}, 422)
		d.json(pat, "PUT", p, object{"access_mode": "private"}, 400)
		d.json(pat, "PUT", p, object{"access_mode": "public"}, 403)
		d.json(pat, "PUT", p, object{"access_mode": "sso_verified"}, 200)
	}
	// Browser tokens are scoped to their issuing deployment edition.
	d.JSON("GET", path+"/subjects", nil, 401)
	d.SignIn()
	if out := d.JSON("GET", path+"/subjects", nil, 200); len(out) != 2 || out["groups"].([]any)[0].(object)["size"] != float64(3) {
		t.Fatal(out)
	}
	change := object{"access_mode": "private", "group_ids": []string{"a"}}
	d.JSON("PUT", path, change, 200)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", d.Tenant, d.Account)
	d.json(pat, "GET", open, nil, 403)
	d.JSON("GET", path+"/subjects", nil, 403)
	d.JSON("PUT", path, change, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2", d.Tenant, d.Account)
	d.json(pat, "GET", open, nil, 200)
	broken.Store(true)
	d.json(pat, "GET", open, nil, 503)
	d.JSON("PUT", path, change, 503)
	d.JSON("GET", path+"/subjects", nil, 503)
	if writes.Load() != 3 {
		t.Fatal(writes.Load())
	}
}
