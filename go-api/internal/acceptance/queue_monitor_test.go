package acceptance_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDatasetMonitorJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	type message struct {
		To            []string
		Subject, HTML string
	}
	deliveries := make(chan message, 8)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m message
		if r.URL.Path != "/emails" || r.Header.Get("Authorization") != "Bearer fixture" || json.NewDecoder(r.Body).Decode(&m) != nil {
			t.Error("bad dataset monitor request")
			w.WriteHeader(400)
			return
		}
		deliveries <- m
		_, _ = fmt.Fprint(w, `{"id":"accepted"}`)
	}))
	defer sink.Close()
	d.env = append(d.env, "ENABLE_DATASETS_QUEUE_MONITOR=true", "QUEUE_MONITOR_INTERVAL=0.025", "QUEUE_MONITOR_THRESHOLD=1", "QUEUE_MONITOR_ALERT_EMAILS=operator@example.org",
		"MAIL_TYPE=resend", "RESEND_API_URL="+sink.URL, "RESEND_API_KEY=fixture", "MAIL_DEFAULT_SEND_FROM=Dify <test@example.org>")
	// An earlier leased job keeps the next job for this dataset waiting.
	pgtest.Exec(t, db, `INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,lease,available_at)
        VALUES($1,$2,'ingest',gen_random_uuid(),now()+interval '5 minutes'),($1,$2,'refresh',NULL,now())`, uuid.NewString(), uuid.NewString())
	stop := d.start("worker")
	defer stop()
	select {
	case m := <-deliveries:
		if len(m.To) != 1 || m.To[0] != "operator@example.org" || !strings.Contains(m.Subject, "Dataset Queue") || !strings.Contains(m.HTML, "has 1 pending tasks (Threshold: 1)") {
			t.Fatal("wrong queue notification")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("missing queue alert")
	}
}
