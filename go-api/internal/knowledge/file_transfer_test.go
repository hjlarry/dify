package knowledge_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func transferError(t *testing.T, err error, want string) {
	t.Helper()
	var problem *identity.Rejection
	if !errors.As(err, &problem) || problem.Code != want {
		t.Fatalf("wanted %s, got %v", want, err)
	}
}

func TestFileTransferLifecycle(t *testing.T) {
	ctx := t.Context()
	store := &repo.Store{Pool: pgtest.Open(t)}
	blobs := blob.Local{Root: t.TempDir()}
	s := usecase.NewTransfers(store, blobs, usecase.TransferLimits{TTL: 1800, PerOwner: 3, Active: 1, Bytes: 1024})
	release, err := s.Hold()
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Hold()
	transferError(t, err, "transfers_busy")
	release()
	ticket, err := s.Prepare(ctx, "a", false)
	if err != nil || len(ticket.Token) < 40 || ticket.TokenDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(ticket.Token))) {
		t.Fatal("invalid ticket", err)
	}
	_, err = s.Open(ctx, ticket.ID, "wrong", "in")
	transferError(t, err, "upload_not_found")
	_, err = s.Load(ctx, "a", ticket.ID, false, 100)
	transferError(t, err, "upload_not_received")
	_, err = s.Receive(ctx, ticket.ID, ticket.Token, domain.TransferFile{Name: strings.Repeat("名", 256)})
	transferError(t, err, "upload_field_too_long")
	input := domain.TransferFile{Name: "a.txt", Media: "text/plain", Data: []byte("hello")}
	got, err := s.Receive(ctx, ticket.ID, ticket.Token, input)
	if err != nil || got.Size != 5 || got.Name != "a.txt" {
		t.Fatal("failed to store", err)
	}
	input.Name = "b.txt"
	same, err := s.Receive(ctx, ticket.ID, ticket.Token, input)
	if err != nil || same != got {
		t.Fatal("non-idempotent receive", err)
	}
	_, err = s.Receive(ctx, ticket.ID, ticket.Token, domain.TransferFile{Data: []byte("different")})
	transferError(t, err, "upload_already_received")
	_, err = s.Load(ctx, "b", ticket.ID, false, 100)
	transferError(t, err, "upload_not_found")
	_, err = s.Load(ctx, "a", ticket.ID, true, 100)
	transferError(t, err, "upload_is_one_file")
	_, err = s.Load(ctx, "a", ticket.ID, false, 4)
	transferError(t, err, "upload_too_large")
	_, _, err = s.Download(ctx, ticket.ID, ticket.Token)
	transferError(t, err, "upload_not_found")
	pgtest.Exec(t, store.Pool, `UPDATE file_transfers SET created_at=now()-interval '6 minutes' WHERE id=$1`, ticket.ID)
	_, err = s.Open(ctx, ticket.ID, ticket.Token, "in")
	transferError(t, err, "upload_link_expired")
	parts, err := s.Load(ctx, "a", ticket.ID, false, 5)
	if err != nil || len(parts) != 1 || string(parts[0].Data) != "hello" || parts[0].Name != "a.txt" {
		t.Fatal("id invalid at link expiry", err)
	}
	out, err := s.Park(ctx, "a", input)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Receive(ctx, out.ID, out.Token, input)
	transferError(t, err, "upload_not_found")
	download, content, err := s.Download(ctx, out.ID, out.Token)
	if err != nil || !bytes.Equal(content, input.Data) || download.Digest != got.Digest {
		t.Fatal("download", err)
	}
	parts, err = s.Load(ctx, "a", out.ID, false, 1024)
	if err != nil || string(parts[0].Data) != "hello" {
		t.Fatal("outgoing file reuse", err)
	}
	pgtest.Exec(t, store.Pool, `UPDATE file_transfers SET expires_at=now() WHERE id=$1`, ticket.ID)
	if err = s.Purge(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if _, err = blobs.Read(ctx, "file_transfers/"+ticket.ID, 1024); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("bytes left", err)
	}
	if _, err = s.Load(ctx, "a", out.ID, false, 1024); err != nil {
		t.Fatal(err)
	}
}

func TestTransferArchiveBudget(t *testing.T) {
	ctx := t.Context()
	s := usecase.NewTransfers(&repo.Store{Pool: pgtest.Open(t)}, blob.Local{Root: t.TempDir()}, usecase.TransferLimits{TTL: 1800, PerOwner: 3, Active: 1, Bytes: 4096})
	ticket, err := s.Prepare(ctx, "owner", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Receive(ctx, ticket.ID, ticket.Token, domain.TransferFile{Name: "x.zip", Data: []byte("x")})
	transferError(t, err, "upload_not_a_zip")
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range []string{"a/", "a/one", "a\\two"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err = w.Write(make([]byte, 1600)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Receive(ctx, ticket.ID, ticket.Token, domain.TransferFile{Name: "x.zip", Data: buf.Bytes()}); err != nil {
		t.Fatal(err)
	}
	_, err = s.Load(ctx, "owner", ticket.ID, false, 4096)
	transferError(t, err, "upload_is_a_folder")
	_, err = s.Load(ctx, "owner", ticket.ID, true, 3199)
	transferError(t, err, "upload_too_large")
	parts, err := s.Load(ctx, "owner", ticket.ID, true, 3200)
	if err != nil || len(parts) != 2 || parts[0].Name != "one" || parts[1].Path != "a/two" || len(parts[0].Data) != 1600 {
		t.Fatal("archive contents", err)
	}
	// A valid directory need not imply readable members. A damaged second
	// member must invalidate the folder, including the first decoded file.
	corrupt := bytes.Clone(buf.Bytes())
	dir, err := zip.NewReader(bytes.NewReader(corrupt), int64(len(corrupt)))
	if err != nil {
		t.Fatal(err)
	}
	offset, err := dir.File[2].DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	corrupt[offset] = 7 // reserved DEFLATE block type
	other, err := s.Prepare(ctx, "owner", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Receive(ctx, other.ID, other.Token, domain.TransferFile{Name: "damaged.zip", Data: corrupt}); err != nil {
		t.Fatal(err)
	}
	parts, err = s.Load(ctx, "owner", other.ID, true, 4096)
	transferError(t, err, "upload_archive_invalid")
	if len(parts) != 0 {
		t.Fatal("partial archive returned")
	}
}

type transferBlobs struct {
	blob.Store
	before func() error
}

func (b *transferBlobs) Create(ctx context.Context, key string, data []byte) error {
	if b.before != nil {
		if err := b.before(); err != nil {
			return err
		}
	}
	return b.Store.Create(ctx, key, data)
}

func TestTransferInterruptedStorage(t *testing.T) {
	ctx := t.Context()
	store := &repo.Store{Pool: pgtest.Open(t)}
	files := &transferBlobs{Store: blob.Local{Root: t.TempDir()}}
	s := usecase.NewTransfers(store, files, usecase.TransferLimits{TTL: 60, PerOwner: 1, Active: 1, Bytes: 100})
	ticket, err := s.Prepare(ctx, "a", false)
	if err != nil {
		t.Fatal(err)
	}
	input := domain.TransferFile{Name: "a.txt", Data: []byte("data")}
	files.before = func() error { return fs.ErrPermission }
	if _, err = s.Receive(ctx, ticket.ID, ticket.Token, input); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if current, err := store.LiveTransfer(ctx, ticket.ID); err != nil || !current.Received.IsZero() {
		t.Fatal("failed upload stayed claimed", err)
	}
	files.before = func() error {
		_, err := s.Prepare(ctx, "a", false)
		return err
	}
	_, err = s.Receive(ctx, ticket.ID, ticket.Token, input)
	transferError(t, err, "upload_not_found")
	if _, err = files.Read(ctx, "file_transfers/"+ticket.ID, 100); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("orphan after eviction", err)
	}
}

func TestTransferMaintenance(t *testing.T) {
	ctx := t.Context()
	store := &repo.Store{Pool: pgtest.Open(t)}
	objects := blob.Local{Root: t.TempDir()}
	s := usecase.NewTransfers(store, objects, usecase.TransferLimits{TTL: 600, PerOwner: 6, Active: 1, Bytes: 100})
	var active usecase.TransferTicket
	for range 4 {
		var err error
		active, err = s.Park(ctx, "a", domain.TransferFile{Data: []byte("x")})
		if err != nil {
			t.Fatal(err)
		}
	}
	pgtest.Exec(t, store.Pool, `UPDATE file_transfers SET expires_at=now() WHERE id<>$1`, active.ID)
	orphan := uuid.NewString()
	keep := []string{"file_transfers/.upload-tmp", "upload_files/" + orphan, "file_transfers/other/" + orphan}
	for _, key := range append(keep, "file_transfers/"+orphan) {
		if err := objects.Create(ctx, key, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, "file_transfers/"+orphan, 10); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("missing row not swept", err)
	}
	for _, key := range keep {
		if _, err := objects.Read(ctx, key, 10); err != nil {
			t.Fatal(key, err)
		}
	}
	expired, err := store.ExpiredTransfers(ctx, 10)
	if err != nil || len(expired) != 3 {
		t.Fatal(expired, err)
	}
	for _, id := range expired {
		if _, err = objects.Read(ctx, "file_transfers/"+id, 10); err != nil {
			t.Fatal("swept a transfer with a row", err)
		}
	}
	if err = s.Purge(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if old, err := store.ExpiredTransfers(ctx, 10); err != nil || len(old) != 0 {
		t.Fatal(old, err)
	}
	if _, _, err = s.Download(ctx, active.ID, active.Token); err != nil {
		t.Fatal("lost active transfer", err)
	}
}
