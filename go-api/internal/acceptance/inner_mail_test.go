package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestInnerMailJourney(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	var rendered atomic.Int32
	recipients := []string{"one@example.org", "two@example.org"}
	type message struct {
		To                  []string
		Subject, HTML, From string
	}
	delivery := make(chan message, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sandbox/run":
			var req struct {
				Network        bool `json:"enable_network"`
				Language, Code string
			}
			if r.Header.Get("X-Api-Key") != "render" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Network || req.Language != "python3" || !strings.Contains(req.Code, "ImmutableSandboxedEnvironment") {
				t.Error("wrong template request")
				w.WriteHeader(400)
				return
			}
			rendered.Add(1)
			_ = json.NewEncoder(w).Encode(object{"code": 0, "data": object{"stdout": "<<RESULT>><b>Dify</b><<RESULT>>\n"}})
		case "/emails":
			var m message
			if r.Header.Get("Authorization") != "Bearer local" || uuid.Validate(r.Header.Get("Idempotency-Key")) != nil || json.NewDecoder(r.Body).Decode(&m) != nil {
				t.Error("wrong mail request")
				w.WriteHeader(400)
				return
			}
			select {
			case delivery <- m:
			default:
				t.Error("unexpected duplicate mail")
			}
			w.WriteHeader(202)
		default:
			t.Error("wrong service")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin", "MAIL_TYPE=resend", "RESEND_API_KEY=local", "RESEND_API_URL="+srv.URL, "MAIL_DEFAULT_SEND_FROM=Dify <test@example.org>", "CODE_EXECUTION_ENDPOINT="+srv.URL, "CODE_EXECUTION_API_KEY=render")
	stop := d.start("api")
	send := func(service, key string, body object, want int) string {
		t.Helper()
		data, _ := d.service("", "POST", "/inner/api/"+service+"/mail", body, want, map[string]string{"X-Inner-Api-Key": key})
		var out object
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out["message"].(string)
	}
	send("enterprise", "plugin", object{}, 401)
	send("billing", "admin", object{}, 401)
	d.Login()
	if !strings.Contains(send("enterprise", "admin", object{"to": []int{}}, 422), "too_short") {
		t.Fatal("empty recipients")
	}
	if msg := send("enterprise", "admin", object{"to": []any{object{"bad": "private"}}, "body": nil}, 422); strings.Contains(msg, "private") || !strings.Contains(msg, `"loc": ["to", 0]`) {
		t.Fatal("validation message")
	}
	for _, service := range []string{"enterprise", "billing"} {
		body := object{"subject": service, "to": recipients, "from": "ignored@example.org", "body": "<b>billing</b>\r\n"}
		if service == "enterprise" {
			body["body"] = "<b>{{SystemName}}</b>"
			body["substitutions"] = object{"SystemName": "Dify"}
		}
		if send(service, "admin", body, 200) != "success" {
			t.Fatal("queue acknowledgement")
		}
	}
	stop()
	if rendered.Load() != 0 || len(delivery) != 0 {
		t.Fatal("mail delivered in API process")
	}
	stopWorker := d.start("worker")
	defer stopWorker()
	want := map[string]string{"enterprise": "<b>Dify</b>", "billing": "<b>billing</b>"}
	d.await("queued inner messages", func() bool {
		select {
		case m := <-delivery:
			if !slices.Equal(m.To, recipients) || m.From != "Dify <test@example.org>" || want[m.Subject] != m.HTML {
				t.Fatal("incorrect mail", m)
			}
			delete(want, m.Subject)
		default:
		}
		return len(want) == 0
	})
	if rendered.Load() != 1 {
		t.Fatal("expected only the Enterprise template to render")
	}
}
