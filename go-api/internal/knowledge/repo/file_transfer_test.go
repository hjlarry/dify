package repo_test

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTransferClaimAndRetention(t *testing.T) {
	ctx := t.Context()
	store := &repo.Store{Pool: pgtest.Open(t)}
	newTransfer := func(owner string) domain.Transfer {
		return domain.Transfer{Owner: owner, TokenDigest: "hash", Direction: "in", ID: uuid.NewString()}
	}
	first, dead, err := store.ReserveTransfer(ctx, newTransfer("a"), 30, 2)
	if err != nil || len(dead) > 0 || first.LinkExpiry().Sub(first.Created) != 30*time.Second {
		t.Fatal(first, dead, err)
	}
	other, _, err := store.ReserveTransfer(ctx, newTransfer("b"), 3600, 1)
	if err != nil || other.LinkExpiry().Sub(other.Created) != 5*time.Minute {
		t.Fatal(other, err)
	}
	first.Digest, first.Media, first.Name, first.Size = "one", "text/plain", "file", 100
	var wins atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if ok, err := store.ClaimTransfer(ctx, first); err != nil {
				t.Error(err)
			} else if ok {
				wins.Add(1)
			}
		})
	}
	group.Wait()
	read, err := store.LiveTransfer(ctx, first.ID)
	if wins.Load() != 1 || err != nil || read.Received.IsZero() || read.Digest != "one" || read.Size != 100 {
		t.Fatal(wins.Load(), read, err)
	}
	wrong := first
	wrong.Digest = "another"
	if err = store.ReleaseTransfer(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.ClaimTransfer(ctx, wrong); err != nil || ok {
		t.Fatal("released the wrong claim", err)
	}
	if err = store.ReleaseTransfer(ctx, first); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.ClaimTransfer(ctx, wrong); err != nil || !ok {
		t.Fatal("unable to retry failed storage", err)
	}
	for range 10 {
		group.Go(func() {
			if _, _, err := store.ReserveTransfer(ctx, newTransfer("a"), 600, 2); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if _, err = store.LiveTransfer(ctx, first.ID); !errors.Is(err, domain.ErrTransferGone) {
		t.Fatal("evicted upload is live", err)
	}
	expired, err := store.ExpiredTransfers(ctx, 100)
	if err != nil || len(expired) != 9 || !slices.Contains(expired, first.ID) {
		t.Fatal(expired, err)
	}
	for _, id := range append(expired, other.ID) {
		if err = store.DeleteTransfer(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.LiveTransfer(ctx, other.ID); err != nil {
		t.Fatal("different owner evicted", err)
	}
	if ids, err := store.ExpiredTransfers(ctx, 1); err != nil || len(ids) > 0 {
		t.Fatal(ids, err)
	}
}
