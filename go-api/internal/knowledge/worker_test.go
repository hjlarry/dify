package knowledge_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type workerStore = usecase.Access
type renewals struct {
	workerStore
	seen chan domain.Job
}

func (r renewals) Renew(ctx context.Context, j domain.Job, ttl time.Duration) error {
	err := r.workerStore.Renew(ctx, j, ttl)
	if err == nil {
		select {
		case r.seen <- j:
		default:
		}
	}
	return err
}

func TestKnowledgeWorkerLease(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	key := c.key()
	ds := c.highQuality(key, "leasing")
	v := c.vectors()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	store := renewals{workerStore: c.svc.Store, seen: make(chan domain.Job, 16)}
	c.svc.Store = store
	// Four ticks outlive the original claim. Leave time for each real
	// PostgreSQL renewal under the full race suite's concurrent load.
	w := usecase.Worker{Service: c.svc}
	blocking := w
	blocking.Lease = 1800 * time.Millisecond
	for _, interrupt := range []string{"lease", "shutdown", "success"} {
		doc := c.createText(key, ds, interrupt, interrupt, nil)
		for len(store.seen) > 0 {
			<-store.seen
		}
		blocked, release := make(chan struct{}), make(chan struct{})
		c.svc.TokenCounter = testEmbedding{beforeCount: func(work context.Context) error {
			close(blocked)
			select {
			case <-work.Done():
				return work.Err()
			case <-release:
				return nil
			}
		}}
		running, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { _, err := blocking.RunOnce(running); done <- err }()
		select {
		case <-blocked:
		case e := <-done:
			stop()
			t.Fatal(e)
		case <-ctx.Done():
			stop()
			t.Fatal(ctx.Err())
		}
		var j domain.Job
		for range 4 {
			select {
			case j = <-store.seen:
				if j.Document != doc {
					stop()
					t.Fatal(j)
				}
			case err := <-done:
				stop()
				t.Fatalf("%s worker exited before four renewals: %v", interrupt, err)
			case <-ctx.Done():
				stop()
				t.Fatal(interrupt, "heartbeat", ctx.Err())
			}
		}
		if ok, e := w.RunOnce(ctx); ok || e != nil {
			stop()
			t.Fatal("duplicate claim", ok, e)
		}
		var want error
		switch interrupt {
		case "lease":
			pgtest.Exec(t, c.Storage.PG, "UPDATE go_knowledge_jobs SET lease=gen_random_uuid() WHERE id=$1", j.ID)
			want = domain.ErrLease
		case "shutdown":
			stop()
			want = context.Canceled
		case "success":
			close(release)
		}
		select {
		case err := <-done:
			stop()
			if !errors.Is(err, want) {
				t.Fatal(interrupt, err)
			}
		case <-ctx.Done():
			stop()
			t.Fatal(ctx.Err())
		}
		c.svc.TokenCounter = testEmbedding{}
		if want != nil {
			c.expire(j)
			if ok, e := w.RunOnce(ctx); !ok || e != nil {
				t.Fatal(ok, e)
			}
		}
		if ok, e := w.RunOnce(ctx); !ok || e != nil {
			t.Fatal(ok, e)
		}
		if d := c.readSource(j); d.Status != "completed" {
			t.Fatal(d)
		}
	}
	if len(v.rows) != 3 {
		t.Fatal("duplicate vectors", v.rows)
	}
}

func TestKnowledgeWorkerFailurePolicy(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "failure")
	c.vectors()
	var log bytes.Buffer
	w := usecase.Worker{Service: c.svc, Logger: slog.New(slog.NewJSONHandler(&log, nil))}
	doc := c.createText(key, ds, "test", "private document", nil)
	c.svc.TokenCounter = testEmbedding{beforeCount: func(context.Context) error { return errors.New("private credentials") }}
	for i := 1; i <= 3; i++ {
		if ok, e := w.RunOnce(ctx); !ok || e != nil {
			t.Fatal(i, ok, e)
		}
		if i < 3 {
			var attempts int
			var reason string
			if e := c.Storage.PG.QueryRow(ctx, "SELECT attempt,last_error FROM go_knowledge_jobs WHERE document_id=$1 AND lease IS NULL AND available_at>now()", doc).Scan(&attempts, &reason); e != nil || attempts != i || strings.Contains(reason, "private") {
				t.Fatal(attempts, reason, e)
			}
			pgtest.Exec(t, c.Storage.PG, `UPDATE go_knowledge_jobs SET available_at=now()-interval '1 second' WHERE document_id=$1`, doc)
		}
	}
	var status, reason string
	if e := c.Storage.PG.QueryRow(ctx, "SELECT indexing_status,error FROM documents WHERE id=$1", doc).Scan(&status, &reason); e != nil || status != "error" || reason == "" || strings.Contains(reason, "private") || strings.Contains(log.String(), "private") {
		t.Fatal(status, reason, e)
	}
	if ok, e := w.RunOnce(ctx); ok || e != nil {
		t.Fatal("exhausted job was delivered", ok, e)
	}
}

func TestDetachedCleanupDoesNotBlockUpdates(t *testing.T) {
	t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.economy(key, "release")
	doc := c.createText(key, ds, "title", "original", nil)
	c.ingest()
	c.refresh()
	update := func(value string) {
		c.call(key, "POST", "/"+ds+"/documents/"+doc+"/update-by-text", object{"name": "title", "text": value}, 200)
		c.ingest()
		c.refresh()
	}
	update("second")
	cleanup := c.claim("files")
	if _, e := c.svc.Store.DetachUploads(ctx, cleanup); e != nil {
		t.Fatal(e)
	}
	if e := c.svc.Store.Retry(ctx, cleanup, time.Hour, "backend offline"); e != nil {
		t.Fatal(e)
	}
	update("third")
	c.expectText(key, ds, "third", "third")
	c.expire(cleanup)
	for range 2 {
		if e := c.svc.CleanFiles(ctx, c.claim("files")); e != nil {
			t.Fatal(e)
		}
	}
}
