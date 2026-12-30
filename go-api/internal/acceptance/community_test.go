package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestCommunityInstallEvent(t *testing.T) {
	for _, optOut := range []string{"true", "false"} {
		t.Run("do-not-track-"+optOut, func(t *testing.T) {
			db := pgtest.Open(t)
			d := isolated(t, db, modelDaemon(t))
			events := make(chan object, 4)
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body object
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				events <- body
				w.WriteHeader(204)
			}))
			defer receiver.Close()
			d.env = append(d.env, "DISABLE_TELEMETRY=false", "DO_NOT_TRACK="+optOut, "TELEMETRY_ENDPOINT="+receiver.URL, "TELEMETRY_FALLBACK_ENDPOINT=")
			d.start("api")
			d.Login()
			var id string
			var reported bool
			if err := db.QueryRow(t.Context(), "SELECT instance_id,install_reported_at IS NOT NULL FROM dify_setups").Scan(&id, &reported); err != nil {
				t.Fatal(err)
			}
			if optOut == "true" {
				if reported || len(events) != 0 {
					t.Fatal("ignored opt-out")
				}
				return
			}
			if !reported || len(events) != 1 {
				t.Fatal("install event was not acknowledged")
			}
			body := <-events
			if len(body) != 10 || body["event"] != "install" || body["version"] != "1.21.1" || body["instance_id"] != id || body["installed_at"] == nil {
				t.Fatal("unexpected install event fields")
			}
		})
	}
}
