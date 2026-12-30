package usecase

import (
	"bytes"
	"context"
	"crypto/sha3"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type packageDestination struct {
	blob.Store
	saved []string
}

func (d *packageDestination) CreateFrom(ctx context.Context, key string, r io.ReadSeeker) error {
	d.saved = append(d.saved, key)
	if err := d.Store.CreateFrom(ctx, key, r); err != nil {
		return err
	}
	if len(d.saved) == 2 {
		return errors.New("internal storage detail")
	}
	return nil
}

type packageRollback struct {
	domain.Store
	discarded []domain.PackageFile
}

func (d *packageRollback) DiscardPackageFiles(_ context.Context, _ domain.Scope, files []domain.PackageFile) {
	d.discarded = files
}

func TestAgentPackageStorageFailure(t *testing.T) {
	ctx := t.Context()
	l := dsl.AgentLimits{Bytes: 2 << 20, Document: 1 << 20, Entries: 12, Image: 1 << 20}
	in := blob.Local{Root: t.TempDir()}
	src := domain.AgentPackageSource{Metadata: domain.AgentMetadata{Metadata: domain.Metadata{Name: "Agent"}}, Uploads: map[string]domain.AgentPackageFile{}, ToolFiles: map[string]domain.AgentPackageFile{},
		Soul: `{"config_files":[{"file_id":"upl","name":"a.txt","file_kind":"upload_file"},{"file_id":"tool","name":"b.pdf","file_kind":"tool_file"}]}`}
	src.Uploads["upl"] = domain.AgentPackageFile{Key: "source/doc", MIME: "text/plain"}
	src.ToolFiles["tool"] = domain.AgentPackageFile{Key: "source/book", MIME: "application/pdf"}
	for _, key := range []string{"source/doc", "source/book"} {
		if err := in.Create(ctx, key, []byte("abc")); err != nil {
			t.Fatal(err)
		}
	}
	assets := domain.AgentAssets{}
	pkg, err := src.Portable(&assets)
	if err != nil {
		t.Fatal(err)
	}
	doc := domain.AgentDocument{Version: domain.DSLVersion, Kind: "app", App: map[string]any{"mode": "agent", "name": "Agent"}, Agent: domain.AgentPackageReference{PackageRef: "a"}, Packages: map[string]domain.AgentPackage{"a": pkg}, Dependencies: []map[string]any{}}
	var b bytes.Buffer
	if err = l.WriteAgentPackage(ctx, &b, doc, assets, in); err != nil {
		t.Fatal(err)
	}
	a, err := l.ReadAgentPackage(ctx, bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	out := &packageDestination{Store: blob.Local{Root: t.TempDir()}}
	store := &packageRollback{}
	s := Service{Apps: store, Auth: &accounts.Console{}, PackageStorage: out, PackageLimits: l, PackageUploads: files.UploadLimits{File: 1, Blocked: []string{"pdf"}}}
	sc := domain.Scope{Tenant: uuid.NewString()}
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	if _, err = s.importAgentPackage(ctx, sc, a, domain.ImportOptions{}); !errors.Is(err, errInvalidAgentPackage) || len(out.saved) != 0 {
		t.Fatalf("blocked %v %v", err, out.saved)
	}
	s.PackageUploads.Blocked = nil
	if _, err = s.importAgentPackage(ctx, sc, a, domain.ImportOptions{}); !errors.Is(err, errAgentPackageWrite) {
		t.Fatal(err)
	}
	fs := store.discarded
	if len(out.saved) != 2 || len(fs) != 2 || out.saved[0] != fs[0].Key || out.saved[1] != fs[1].Key || fs[0].Hash != fmt.Sprintf("%x", sha3.Sum256([]byte("abc"))) || fs[1].Hash != "" {
		t.Fatalf("pending files %v %v", fs, out.saved)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}
