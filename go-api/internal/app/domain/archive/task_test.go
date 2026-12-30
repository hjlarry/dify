package archive

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMonthlyArchiveSelection(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	p := Period{2026, 12}
	rows := []Bundle{{Period: p, Ref: Ref{"01", "a"}, Runs: 2, Bytes: 10, ArchivedAt: now}, {Period: Period{2025, 12}, Ref: Ref{"01", "old"}}, {Period: p, Ref: Ref{"02", "a"}, Runs: 4, Bytes: 3, ArchivedAt: now.Add(-time.Hour)}}
	grouped := Group(rows)
	if len(grouped) != 2 || grouped[0].Runs != 6 || grouped[0].Bytes != 13 || !grouped[0].Latest.Equal(now) {
		t.Fatal("month aggregation")
	}
	m := grouped[0]
	const id = "4f381129061c3190763efc99ecc64123"
	if m.DownloadID("tenant") != id {
		t.Fatal("different Python download ID", m.DownloadID("tenant"))
	}
	pending, queued := m.Queue("tenant", "owner", Task{}, now)
	if !queued || pending.ID != id || pending.Job == "" || !pending.Valid("tenant", id, now) || pending.Valid("other", id, now) {
		t.Fatal("invalid identity")
	}
	slices.Reverse(m.Bundles)
	if m.DownloadID("tenant") != id {
		t.Fatal("ordering")
	}
	current := append(slices.Clone(m.Bundles), Bundle{Period: p, Ref: Ref{"03", "new"}})
	if result, ok := pending.Select(current); !ok || len(result) != 2 || result[0].Shard != "01" {
		t.Fatal("changed snapshot")
	}
	pending.Refs = nil
	if _, ok := pending.Select(current); !ok {
		t.Fatal("legacy ID-only task")
	}
	current[0].Shard = "changed"
	if _, ok := pending.Select(current); ok {
		t.Fatal("matched a replaced shard")
	}
	current[0].Shard = "02"
	current[2].Deletion = Pending
	if _, ok := pending.Select(current); ok {
		t.Fatal("downloadable during deletion")
	}
	current[0].Deletion = Failed
	current[1].Deletion = Processing
	if Group(current)[0].Deletion != Failed {
		t.Fatal("deletion priority")
	}
}

func TestArchiveTaskAttempts(t *testing.T) {
	now := time.Now().UTC()
	m := Month{Period: Period{2026, 9}, Bundles: []Bundle{{Ref: Ref{"s", "id"}}}}
	first, _ := m.Queue("t", "actor", Task{}, now)
	second, ok := m.Queue("t", "other", first, now.Add(119*time.Second))
	if ok || second.Actor != first.Actor || second.Job != first.Job {
		t.Fatal("duplicate dispatch")
	}
	processing := first.Claim(now)
	retried, ok := m.Queue("t", "other", processing, now.Add(2*time.Minute))
	if !ok || retried.Job != first.Job || retried.Attempts != 1 {
		t.Fatal("redelivery")
	}
	ready := retried.Claim(now).Complete(20, now)
	if ready.Key == processing.ObjectKey() || !strings.HasSuffix(ready.Key, ready.Execution+".zip") || ready.Status != Ready {
		t.Fatal("execution isolation")
	}
	b, _ := json.Marshal(ready.Download)
	if strings.Contains(string(b), ready.Job) || strings.Contains(string(b), "actor") || strings.Contains(string(b), ready.Execution) {
		t.Fatal("private data in download")
	}
	failed := retried.Claim(now).Claim(now).Claim(now)
	if failed.Attempts != 3 || failed.Status != Failed || failed.Finished == nil {
		t.Fatal("attempt budget")
	}
	newTask, ok := m.Queue("t", "other", failed, now)
	if !ok || newTask.Job == first.Job || newTask.Attempts != 0 || newTask.Actor != "other" {
		t.Fatal("explicit retry")
	}
}
