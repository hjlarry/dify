package adapter

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestArchiveInventory(t *testing.T) {
	ctx := t.Context()
	a := ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}
	w, b, data := publishFixture(t)
	m := b.WorkspaceMonth
	store := func(w archive.Window) archive.Stored {
		t.Helper()
		groups, err := w.Batches(b.Runs)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := a.PublishHistory(ctx, w, groups[0], data, false)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	first := store(w)
	scan := func(count, runs int) archive.Inventory {
		t.Helper()
		result, err := a.Inventory(ctx, m)
		if err != nil || len(result.Entries) != count || len(result.Seen) != runs {
			t.Fatal(count, runs, err, result)
		}
		return result
	}
	inventory := scan(1, 1)
	other := m
	other.Tenant = uuid.NewString()
	if err := a.RefreshIndexes(ctx, other, inventory.Entries); !errors.Is(err, errArchiveScope) {
		t.Fatal("copied foreign index", err)
	}
	for range 2 {
		if err := a.RefreshIndexes(ctx, m, inventory.Entries); err != nil {
			t.Fatal(err)
		}
	}
	// An existing shard index must never hide a published manifest after
	// a crash before catalog and index updates.
	next := uuid.NewString()
	b.Runs[0].ID = next
	data["workflow_runs"][0]["id"] = next
	second := store(w)
	inventory = scan(2, 2)
	if err := a.RefreshIndexes(ctx, m, inventory.Entries); err != nil {
		t.Fatal(err)
	}
	prefix, _ := bundlePrefix(m, first.Bundle)
	keys, err := a.Bundles.ListTree(ctx, prefix)
	if err != nil || len(keys) != 8 {
		t.Fatal(keys, err)
	}
	for _, key := range keys {
		if err = a.Bundles.Remove(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	// Permanent file deletion leaves the old shard's membership intact.
	current := scan(1, 2)
	if !current.Seen[first.IDs[0]] || current.Entries[0].Ref != second.Ref {
		t.Fatal(current)
	}
	w.Shards = 2
	id := uuid.MustParse(next)
	w.Shard = int(id[15] & 1)
	store(w)
	if _, err := a.Inventory(ctx, m); !errors.Is(err, errArchiveData) {
		t.Fatal("duplicate across shards", err)
	}
	key := strings.Split(prefix, "/bundle=")[0] + "/index.json"
	raw, err := a.Bundles.Read(ctx, key, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Bundles.Replace(ctx, key, []byte(strings.ReplaceAll(string(raw), m.Tenant, uuid.NewString()))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Inventory(ctx, m); !errors.Is(err, errArchiveScope) {
		t.Fatal("cross-tenant index", err)
	}
}
