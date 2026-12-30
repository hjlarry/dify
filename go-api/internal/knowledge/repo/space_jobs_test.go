package repo

import (
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func TestSpaceDeliveryQueues(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer cache.Close()
	store := SpaceJobs{Cache: cache, Prefix: "ks", Cloud: true, Timeout: time.Hour}
	if err := store.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	d := domain.SpaceDelivery{ID: uuid.NewString(), Type: "document.compile", Attempts: 1, Payload: map[string]string{"attemptId": uuid.NewString()}}
	p := domain.SpacePublication{Delivery: d, High: true}
	if err := store.Publish(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Claim(ctx, domain.SpaceDocumentQueue); err != nil || ok {
		t.Fatal(err)
	}
	job, ok, err := store.Claim(ctx, domain.SpacePriorityQueue)
	if err != nil || !ok || job.ID != d.ID || job.Receipt == "" || job.Delivery.ID != d.ID {
		t.Fatal(job, err)
	}
	if err := store.Publish(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := store.Renew(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := store.Settle(ctx, job, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Millisecond)
	retry, ok, err := store.Claim(ctx, job.Queue)
	if err != nil || !ok || retry.Retries != 1 || retry.Receipt == job.Receipt {
		t.Fatal(retry, err)
	}
	if err := store.Settle(ctx, retry, 0); err != nil {
		t.Fatal(err)
	}
	p.RunAfter = time.Now().Add(25 * time.Hour).UnixMilli()
	if err := store.Publish(ctx, p); !errors.Is(err, domain.ErrSpaceSchedule) {
		t.Fatal(err)
	}
	bad := domain.SpaceJob{ID: uuid.NewString(), Operation: "delivery", Delivery: &d}
	if err := store.queue(job.Queue).Schedule(ctx, bad.ID, bad, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Claim(ctx, job.Queue); !errors.Is(err, db.ErrDelivery) || ok {
		t.Fatal("mismatched delivery ID", err)
	}
	if len(server.Keys()) != 0 {
		t.Fatal(server.Keys())
	}
}

func TestSpaceDeliverySweeps(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer cache.Close()
	s := SpaceJobs{Cache: cache, Timeout: time.Hour}
	const op = "source.execute"
	ops := domain.SpaceOperations()
	old := domain.SpaceJob{ID: uuid.NewString(), Expires: time.Now().Add(-time.Minute).UnixMilli(), Operation: op}
	if err := s.queue(ops[op]).Schedule(ctx, old.ID, old, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.Sweeps(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, queue := range domain.SpaceOperations() {
		job, ok, err := s.Claim(ctx, queue)
		if err != nil || !ok || job.Expires < now.Add(2*time.Minute).UnixMilli() || job.Delivery != nil || ops[job.Operation] != queue || job.ID == old.ID {
			t.Fatal(job, err)
		}
		delete(ops, job.Operation)
		if err := s.Settle(ctx, job, 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(ops) != 0 || len(server.Keys()) != 0 {
		t.Fatal(ops, server.Keys())
	}
}
