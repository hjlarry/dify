package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type retainedObject struct{ blob.Store }

func (retainedObject) Remove(context.Context, string) error { return nil }

func TestArchiveDeletionRetry(t *testing.T) {
	ctx := t.Context()
	a, task, rows := sampleBundles(t)
	pass := func() error { return nil }
	if _, err := a.Prepare(ctx, task, rows, pass); err != nil {
		t.Fatal(err)
	}
	m := archive.WorkspaceMonth{Tenant: task.Tenant, Period: task.Period}
	prefix, _ := bundlePrefix(m, rows[0])
	manifest := prefix + "/manifest.json"
	peer := strings.Replace(task.ObjectKey(), "month=03/", "month=04/", 1)
	if err := a.Exports.Create(ctx, peer, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	keep := prefix + "2/keep"
	if err := a.Bundles.Create(ctx, keep, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.Purge(ctx, m, rows, pass), errArchiveScope) {
		t.Fatal("deleted without a claim")
	}
	for i := range rows {
		rows[i].Deletion = archive.Processing
	}
	lost := errors.New("lease lost")
	calls := 0
	err := a.Purge(ctx, m, rows, func() error {
		calls++
		if calls > 1 {
			return lost
		}
		return nil
	})
	if !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if _, err = a.Bundles.Read(ctx, manifest, 65536); err != nil {
		t.Fatal("removed identity manifest too early", err)
	}
	partial := a
	partial.Bundles = retainedObject{a.Bundles}
	if !errors.Is(partial.Purge(ctx, m, rows, pass), errArchiveData) {
		t.Fatal("trusted an incomplete delete")
	}
	partial = a
	partial.Exports = retainedObject{a.Exports}
	if !errors.Is(partial.Purge(ctx, m, rows, pass), errArchiveData) {
		t.Fatal("ignored lingering zip")
	}
	if _, err := a.Bundles.Read(ctx, manifest, 65536); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("bundle incomplete", err)
	}
	for range 2 {
		if err := a.Purge(ctx, m, rows, pass); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Exports.Read(ctx, task.ObjectKey(), 1); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("zip remains", err)
	}
	if _, err := a.Exports.Read(ctx, peer, 4); err != nil {
		t.Fatal("other month affected", err)
	}
	if _, err := a.Bundles.Read(ctx, keep, 4); err != nil {
		t.Fatal("other bundle affected", err)
	}
}

func TestArchiveDeletionIdentity(t *testing.T) {
	ctx := t.Context()
	a, task, rows := sampleBundles(t)
	m := archive.WorkspaceMonth{Tenant: task.Tenant, Period: task.Period}
	row := rows[0]
	row.Deletion = archive.Processing
	view, err := a.manifest(ctx, m, row)
	if err != nil {
		t.Fatal(err)
	}
	view.Tenant = uuid.NewString()
	raw, _ := json.Marshal(view)
	if err := a.Bundles.Replace(ctx, view.Prefix+"/manifest.json", raw); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []archive.Ref{row.Ref, {Shard: "..", Bundle: "escape"}, {Shard: row.Shard, Bundle: "../a"}} {
		row.Ref = ref
		if err = a.Purge(ctx, m, []archive.Bundle{row}, func() error { return nil }); !errors.Is(err, errArchiveScope) {
			t.Fatal(err)
		}
	}
	if keys, err := a.Bundles.ListTree(ctx, view.Prefix); err != nil || len(keys) != 4 {
		t.Fatal("changed non-matching archive", keys, err)
	}
}
