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
			fmt.Fprint(w, `{"License":{"status":"active"}}`)
		case "/inner/api/sso/app/last-update-time":
			switch mode.Load() {
			case 1:
				fmt.Fprint(w, `"2024-03-01T00:00:00.000001Z"`)
			case 2:
				w.WriteHeader(503)
			default:
				fmt.Fprint(w, `"2024-03-01T00:00:00Z"`)
			}
		case "/inner/api/webapp/access-mode/id":
			switch r.URL.Query().Get("appId") {
			case one:
				fmt.Fprint(w, `{"accessMode":"sso_verified"}`)
			case two:
				fmt.Fprint(w, `{"accessMode":"private"}`)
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
