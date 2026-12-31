package telemetry_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

type interruptedSweep struct {
	blob.Store
	deny string
}

func (s interruptedSweep) Remove(ctx context.Context, key string) error {
	if key == s.deny {
		return fs.ErrPermission
	}
	return s.Store.Remove(ctx, key)
}

func TestTracePayloadSweep(t *testing.T) {
	ctx := t.Context()
	objects := blob.Local{Root: t.TempDir()}
	// March 2 in UTC, so February 29 must survive even on a March 3 worker.
	now := time.Date(2024, 3, 3, 1, 0, 0, 0, time.FixedZone("east", 8*3600))
	expired := []string{"trace_payloads/2023-01-01/event/a.json", "trace_payloads/2024-02-28/export/b.json"}
	kept := []string{"ops_trace/2020-01-01/a.json", "telemetry/2020-01-01/b", "trace_payloads/2024-02-29/event/c.json", "trace_payloads/2024-03-01/d", "trace_payloads/2023-02-29/e", "trace_payloads/0000-01-01/f", "trace_payloads/unknown/g", "trace_payloads/2024-01-01", "trace_payloads-other/2020-01-01/h"}
	if err := telemetry.SweepPayloads(ctx, objects, now); err != nil {
		t.Fatal(err)
	}
	for _, key := range append(expired, kept...) {
		if err := objects.Create(ctx, key, []byte("test")); err != nil {
			t.Fatal(err)
		}
	}
	if err := telemetry.SweepPayloads(ctx, interruptedSweep{objects, expired[0]}, now); err == nil {
		t.Fatal("missed removal failure")
	}
	if _, err := objects.Size(ctx, expired[1]); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("stopped after first failure", err)
	}
	if _, err := objects.Size(ctx, expired[0]); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := telemetry.SweepPayloads(canceled, objects, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for range 2 {
		if err := telemetry.SweepPayloads(ctx, objects, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range expired {
		if _, err := objects.Size(ctx, key); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("did not expire", key, err)
		}
	}
	for _, key := range kept {
		if n, err := objects.Size(ctx, key); err != nil || n != 4 {
			t.Fatal("lost", key, err)
		}
	}
}
