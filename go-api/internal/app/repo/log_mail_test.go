package repo_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func TestLogExportMailReservation(t *testing.T) {
	store, sc := logQueue(t)
	ctx := t.Context()
	task := domain.NewExportTask(sc, "workflow", uuid.NewString(), domain.ExportFilters{}, nil, nil, time.Now())
	if err := store.SaveExport(ctx, task, ""); err != nil {
		t.Fatal(err)
	}
	check := func(op, token, want string, owner bool) {
		t.Helper()
		state, deadline, err := store.ChangeExportMail(ctx, task, op, token)
		if err != nil || state != want || (deadline != nil) != owner {
			t.Fatal(op, state, deadline, err)
		}
	}
	check("get", "", "off", false)
	check("enable", "wait", "waiting", false)
	check("disable", "", "off", false)
	check("queue", "no", "off", false)
	check("enable", "wait", "waiting", false)
	claim, err := store.ClaimExport(ctx, sc.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := store.FinishExport(ctx, claim, true)
	if err != nil {
		t.Fatal(err)
	}
	wrong := task
	wrong.Account = uuid.NewString()
	if _, _, err = store.ChangeExportMail(ctx, wrong, "enable", "other"); !errors.Is(err, domain.ErrExportMissing) {
		t.Fatal(err)
	}
	check("queue", "first", "queued", true)
	check("queue", "first", "queued", true)
	check("restore", "other", "off", false)
	check("disable", "", "queued", false)
	check("restore", "first", "off", false)
	check("get", "", "waiting", false)
	var wg sync.WaitGroup
	var owners atomic.Int32
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op := []string{"enable", "queue"}[i%2]
			state, expires, err := store.ChangeExportMail(ctx, task, op, uuid.NewString())
			if err != nil || state != "queued" {
				t.Error(state, err)
			}
			if expires != nil {
				if !expires.Equal(*ready.Expires) {
					t.Error(expires, ready.Expires)
				}
				owners.Add(1)
			}
		}()
	}
	wg.Wait()
	if owners.Load() != 1 {
		t.Fatal(owners.Load())
	}
	check("get", "", "queued", false)
	check("enable", "later", "queued", false)
	key := "dify:workflow_log_export:{" + sc.Tenant + "}:" + task.Target + ":" + task.ID
	if ttl := store.Cache.TTL(ctx, key+":email").Val(); ttl < 6*24*time.Hour || ttl > 7*24*time.Hour {
		t.Fatal(ttl)
	}
}
