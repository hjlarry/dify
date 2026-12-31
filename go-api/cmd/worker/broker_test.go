package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestCutoverBroker(t *testing.T) {
	t.Setenv("CELERY_WORKER_QUEUES", " team_mail, team_mail, ,workflow_team")
	t.Setenv("CELERY_QUEUES", "fast_lane")
	t.Setenv("OPS_TRACE_QUEUE", "trace_lane")
	srv := miniredis.RunT(t)
	url := "redis://" + srv.Addr() + "/3"
	ctx := t.Context()
	client := redis.NewClient(&redis.Options{Addr: srv.Addr(), DB: 3})
	defer func() { _ = client.Close() }()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(block bool, ready, unacked, index int64) {
		t.Helper()
		var buf bytes.Buffer
		err := checkBroker(ctx, url, "test", slog.New(slog.NewJSONHandler(&buf, nil)))
		var row struct {
			Queued  map[string]int64 `json:"pending"`
			Unacked int64            `json:"unacked"`
			Index   int64            `json:"unacked_index"`
		}
		require(json.Unmarshal(buf.Bytes(), &row))
		var n int64
		for _, length := range row.Queued {
			n += length
		}
		if (err != nil) != block || n != ready || row.Unacked != unacked || row.Index != index || bytes.Contains(buf.Bytes(), []byte("never-log")) {
			t.Fatalf("unexpected inventory %v: %s", err, buf.String())
		}
	}
	// A wrong database or prefix is not evidence of a drained queue.
	require(client.SAdd(ctx, "other:_kombu.binding.dataset", "never-log").Err())
	require(client.LPush(ctx, "other:dataset", "never-log").Err())
	check(true, 0, 0, 0)
	require(client.SAdd(ctx, "test:_kombu.binding.dataset", "never-log").Err())
	check(false, 0, 0, 0)
	keys := []string{"test:team_mail", "test:workflow_team\x06\x163", "test:workflow_professional\x06\x166", "test:workflow_sandbox\x06\x169", "test:fast_lane", "test:trace_lane",
		"test:knowledge_fs_lifecycle", "test:knowledge_fs_upgrade", "test:knowledge_fs_priority_document", "test:knowledge_fs_document",
		"test:knowledge_fs_dispatch", "test:knowledge_fs_research", "test:knowledge_fs_maintenance", "test:knowledge_fs_source\x06\x169",
	}
	for _, key := range keys {
		require(client.LPush(ctx, key, "never-log").Err())
	}
	check(true, int64(len(keys)), 0, 0)
	for _, key := range keys {
		if v, err := client.LPop(ctx, key).Result(); err != nil || v != "never-log" {
			t.Fatal("audit changed a delivery", err)
		}
	}
	require(client.HSet(ctx, "test:unacked", "id", "never-log").Err())
	check(true, 0, 1, 0)
	require(client.ZAdd(ctx, "test:unacked_index", redis.Z{Member: "id", Score: 42}).Err())
	check(true, 0, 1, 1)
	require(client.Del(ctx, "test:unacked").Err())
	check(true, 0, 0, 1)
	require(client.Del(ctx, "test:unacked_index").Err())
	check(false, 0, 0, 0)
	require(client.Set(ctx, "test:workflow", "never-log", 0).Err())
	if err := checkBroker(ctx, url, "test", slog.Default()); err == nil {
		t.Fatal("unexpected Redis type accepted")
	}
	for _, invalid := range []string{"", "amqp://localhost", "redis://localhost/not-a-number"} {
		if err := checkBroker(ctx, invalid, "", slog.Default()); err == nil {
			t.Fatal("invalid URL accepted")
		}
	}
}
