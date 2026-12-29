package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentResourceWorkers(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	tenant, agent := uuid.NewString(), uuid.NewString()
	seed := func(ref, status string) {
		t.Helper()
		pgtest.Exec(t, pg, `INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref,status)
            VALUES($1,$2,$3,$4,$5)`, uuid.NewString(), tenant, agent, ref, status)
	}
	seed("first", "retired")
	seed("protected", "active")
	var first, second atomic.Int32
	block := make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b object
		if r.URL.Path != "/home-snapshots/delete" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" || json.NewDecoder(r.Body).Decode(&b) != nil {
			t.Error("unexpected Agent request", r.URL)
			w.WriteHeader(400)
			return
		}
		switch b["snapshot_ref"] {
		case "first":
			first.Add(1)
			select {
			case <-r.Context().Done():
				return
			case <-block:
			}
		case "second":
			second.Add(1)
		default:
			t.Error("active snapshot selected")
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	defer release()
	d.env = append(d.env, "AGENT_BACKEND_BASE_URL="+server.URL, "AGENT_BACKEND_API_TOKEN=local")
	stop1 := d.start("worker")
	d.await("first resource request", func() bool { return first.Load() > 0 })
	seed("second", "retired")
	stop2 := d.start("worker")
	settled := func(pending int) bool {
		var ok bool
		if err := pg.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM agent_home_snapshots WHERE status='active')=1
            AND (SELECT count(*) FROM agent_home_snapshots WHERE status='retired')=$1
            AND (SELECT count(*) FROM go_agent_collection)=$1`, pending).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	d.await("second worker while the first is still blocked", func() bool { return second.Load() > 0 && settled(1) })
	release()
	d.await("both releases", func() bool { return settled(0) })
	stop2()
	stop1()
	if first.Load() != 1 || second.Load() != 1 {
		t.Fatal(first.Load(), second.Load())
	}
}
