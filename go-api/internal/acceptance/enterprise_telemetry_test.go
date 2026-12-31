package acceptance_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	collect "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestEnterpriseTelemetryJourney(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	seed := d.start("api")
	d.Login()
	app := d.JSON("POST", "apps", object{"name": "Rated", "mode": "chat"}, 201)["id"].(string)
	key := d.JSON("POST", "apps/"+app+"/api-keys", object{}, 201)["token"].(string)
	seed()
	tenant := d.Tenant
	user, chat, message := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO end_users(id,tenant_id,app_id,type,session_id,external_user_id) VALUES($1,$2,$3,'service_api','visitor','visitor')", user, tenant, app)
	pgtest.Exec(t, pg, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_end_user_id)
        VALUES($1,$2,'chat','Direct','{}','normal','api',$3)`, chat, app, user)
	pgtest.Exec(t, pg, `INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,from_end_user_id)
        VALUES($1,$2,$3,'{}','hello','[]',0,'goodbye',0,'USD','api',$4)`, message, app, chat, user)
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "local" || r.Header.Get("Authorization") != "" {
			t.Error("enterprise header mismatch")
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/info":
			enc.Encode(object{"License": object{"status": "active"}, "EnableEmailPasswordLogin": true})
		case "GET /inner/api/workspace/" + tenant + "/info", "POST /inner/api/webapp/access-mode", "DELETE /inner/api/webapp/clean":
			enc.Encode(object{})
		case "POST /inner/api/app-deploy/lifecycle/app-deletable":
			enc.Encode(object{"deletable": true})
		default:
			t.Error("unexpected enterprise call", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ee.Close)
	packets := make(chan *collect.ExportMetricsServiceRequest, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/metrics" || r.Header.Get("Authorization") != "Bearer receiver" || r.Header.Get("Enterprise-Api-Secret-Key") != "" {
			t.Error("unexpected collector request", r.URL.Path)
		}
		data, err := io.ReadAll(r.Body)
		packet := new(collect.ExportMetricsServiceRequest)
		if err != nil || proto.Unmarshal(data, packet) != nil {
			t.Error("wrong OTLP body")
			return
		}
		packets <- packet
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	t.Cleanup(receiver.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=local",
		"ENTERPRISE_TELEMETRY_ENABLED=true", "ENTERPRISE_OTLP_ENDPOINT="+receiver.URL, "ENTERPRISE_OTLP_API_KEY=receiver")
	stop := d.start("api")
	d.SignIn()
	created := d.JSON("POST", "apps", object{"mode": "workflow", "name": "Telemetry"}, 201)["id"].(string)
	d.JSON("POST", "apps/"+created+"/name", object{"name": "Changed"}, 200)
	for range 2 {
		d.JSON("POST", "apps/"+created+"/site-enable", object{"enable_site": false}, 200)
		d.JSON("POST", "apps/"+created+"/api-enable", object{"enable_api": false}, 200)
	}
	d.JSON("DELETE", "apps/"+created, nil, 204)
	rate := func(actor string, rating any, code int) {
		t.Helper()
		d.service(key, "POST", "/v1/messages/"+message+"/feedbacks", object{"user": actor, "rating": rating, "content": "sensitive-feedback"}, code)
	}
	rate("someone", "like", 404)
	rate("visitor", "like", 200)
	rate("visitor", "dislike", 200)
	rate("visitor", nil, 200)
	stop()
	const due = "go:enterprise_telemetry:due"
	ids, err := d.cache.ZMembers(due)
	if err != nil || len(ids) != 7 {
		t.Fatal("unexpected queued event count", len(ids), err)
	}
	for _, id := range ids {
		if data, err := d.cache.Get("go:enterprise_telemetry:body:" + id); err != nil || strings.Contains(data, "sensitive-feedback") {
			t.Fatal("incorrect feedback redaction")
		}
	}
	stop = d.start("worker")
	d.await("enterprise events delivered", func() bool { return !d.cache.Exists(due) })
	stop()
	if len(packets) != 1 {
		t.Fatal("unexpected number of exports", len(packets))
	}
	counts := map[string]int64{}
	for _, item := range (<-packets).ResourceMetrics[0].ScopeMetrics[0].Metrics {
		for _, p := range item.GetSum().DataPoints {
			labels := map[string]string{}
			for _, v := range p.Attributes {
				labels[v.Key] = v.Value.GetStringValue()
			}
			target := created
			if item.Name == "dify.feedback.total" {
				target = app
			}
			if labels["tenant_id"] != tenant || labels["app_id"] != target || len(labels) > 3 {
				t.Fatal("wrong labels", item.Name)
			}
			counts[item.Name] += p.GetAsInt()
		}
	}
	if counts["dify.app.created.total"] != 1 || counts["dify.app.updated.total"] != 3 || counts["dify.app.deleted.total"] != 1 || counts["dify.feedback.total"] != 2 || len(counts) != 4 {
		t.Fatal(counts)
	}
}
