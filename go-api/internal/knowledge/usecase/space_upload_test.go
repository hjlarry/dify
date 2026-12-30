package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestSpaceUploadBudget(t *testing.T) {
	b := newUploadBudget()
	acquire := func(n int64) func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		release, err := b.reserve(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	blocked := func(n int64) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		defer cancel()
		if _, err := b.reserve(ctx, n); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("admitted request over budget", err)
		}
	}
	first := acquire(4 << 20)
	second := acquire(6 << 20)
	blocked(1)
	first()
	blocked(25 << 20)
	third := acquire(24 << 20)
	second()
	blocked(100 << 20)
	third()
	exclusive := acquire(100 << 20)
	blocked(1)
	exclusive()
	first = acquire(15 << 20)
	second = acquire(15 << 20)
	second()
	first()
}
func TestSpaceSmallUploadConfirmation(t *testing.T) {
	ctx := t.Context()
	s := Service{Files: Files{Objects: blob.Local{Root: t.TempDir()}}}
	g := domain.SpaceGrant{Space: uuid.NewString()}
	g.Tenant, g.Resource = uuid.NewString(), uuid.NewString()
	key := "namespaces/" + g.Tenant + "/spaces/" + g.Space + "/uploads/" + g.Resource + "/source"
	upload := domain.SpaceUpload{Body: []byte("body")}
	sum := sha256.Sum256(upload.Body)
	meta := map[string]string{"tenant_id": g.Tenant, "knowledge_space_id": g.Space, "upload_session_id": g.Resource, "checksum_sha256_base64": base64.StdEncoding.EncodeToString(sum[:])}
	cause := &domain.ProductFailure{Details: domain.Object{"code": "KNOWLEDGE_FS_INTERNAL_ERROR"}}
	check := func(err error, want bool) {
		t.Helper()
		if s.canCompleteSmallUpload(ctx, g, upload, err) != want {
			t.Fatalf("completion after %v, want %v", err, want)
		}
	}
	save := func() {
		t.Helper()
		if _, err := s.Files.PutSpaceObject(ctx, key, upload.Body, meta, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	check(cause, false)
	save()
	check(cause, true)
	check(&domain.ProductFailure{Status: 403, Details: cause.Details}, false)
	check(&domain.ProductFailure{Status: 503, Details: domain.Object{"code": "other"}}, false)
	check(domain.ErrRetrieval, false)
	if err := s.Files.Objects.Replace(ctx, domain.SpaceObjectRoot+key, []byte("xxxx")); err != nil {
		t.Fatal(err)
	}
	check(cause, false)
	for id, value := range meta {
		meta[id] = "other"
		save()
		check(cause, false)
		meta[id] = value
	}
}

func TestSpaceAdoptUpload(t *testing.T) {
	ctx := t.Context()
	f := Files{Objects: blob.Local{Root: t.TempDir()}}
	u := domain.StagedUpload{StageKey: domain.StageKey{Tenant: uuid.NewString()}, Remote: uuid.NewString(), Session: uuid.NewString(), Media: "text/markdown", Size: 4, Checksum: "Iw2DWNyOiJC0xY3utikS7i8gNXrpKlzIYbmOaP4xrLU="}
	u.Key = "upload_files/" + u.Tenant + "/file.md"
	key := sessionObjectKey(u.Tenant, u.Remote, u.Session)
	if err := f.Objects.Create(ctx, u.Key, []byte("xxxx")); err != nil {
		t.Fatal(err)
	}
	if err := f.adoptStage(ctx, u); !errors.Is(err, domain.ErrSpaceChecksum) {
		t.Fatal(err)
	}
	if _, err := f.SpaceObject(ctx, key); !errors.Is(err, domain.ErrSpaceObjectMissing) {
		t.Fatal(err)
	}
	if err := f.Objects.Replace(ctx, u.Key, []byte("body")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.adoptStage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Objects.Remove(ctx, domain.SpaceObjectRoot+key); err != nil {
		t.Fatal(err)
	}
	if err := f.adoptStage(ctx, u); err != nil {
		t.Fatal(err)
	}
	other := u
	other.Key += ".other"
	if err := f.Objects.Create(ctx, other.Key, []byte("body")); err != nil {
		t.Fatal(err)
	}
	if err := f.adoptStage(ctx, other); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	if obj, err := f.SpaceObject(ctx, key); err != nil || obj.Source != u.Key || obj.Metadata["tenant_id"] != u.Tenant || obj.Size != 4 {
		t.Fatal(obj, err)
	}
	if size, err := f.Objects.Size(ctx, domain.SpaceObjectRoot+key); size != 0 || err != nil {
		t.Fatal(size, err)
	}
}
