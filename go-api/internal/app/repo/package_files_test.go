package repo_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestAgentImportStagedFiles(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	objects := blob.Local{Root: t.TempDir()}
	s.Objects = objects
	stage := func(tenant, kind string) domain.PackageFile {
		t.Helper()
		f := domain.PackageFile{Kind: kind, Name: "test.txt", Extension: "txt", MIME: "text/plain", Hash: "abc", Size: 3}
		f.Allocate(tenant)
		if err := objects.Create(ctx, f.Key, []byte("abc")); err != nil {
			t.Fatal(err)
		}
		return f
	}
	upload, tool := stage(sc.Tenant, "upload_file"), stage(sc.Tenant, "tool_file")
	foreign := stage(uuid.NewString(), "tool_file")
	unused := stage(sc.Tenant, "skill")
	damaged := domain.PackageFile{Invalid: "checksum_mismatch"}
	cfg, err := domain.PortableAgentSoul(fmt.Sprintf(`{"config_files":[{"name":"a","file_id":"%s","file_kind":"upload_file"},{"name":"b","file_id":"%s","file_kind":"tool_file"}]}`, upload.ID, tool.ID))
	if err != nil {
		t.Fatal(err)
	}
	header := map[string]any{"name": "Attached", "mode": "agent"}
	doc := domain.AgentDocument{Version: "0.7.0", Kind: "app", App: header, Agent: domain.AgentPackageReference{PackageRef: "a"}, Packages: map[string]domain.AgentPackage{"a": {Metadata: header, Soul: cfg, Schema: 1}}}
	it, icon := "image", uuid.NewString()
	in, err := doc.PrepareImport(domain.ImportOptions{IconType: &it, Icon: &icon}, true)
	if err != nil {
		t.Fatal(err)
	}
	in.Files = []domain.PackageFile{damaged, upload, tool}
	if _, _, err = s.ImportAgent(ctx, sc, in); !errors.Is(err, domain.ErrIcon) {
		t.Fatalf("unknown override %v", err)
	}
	*in.App.Icon = upload.ID
	*in.Agent.Icon = upload.ID
	if _, warnings, err := s.ImportAgent(ctx, sc, in); err != nil || len(warnings) != 0 {
		t.Fatalf("retry after rollback %v %v", err, warnings)
	}
	var used bool
	if err = s.Pool.QueryRow(ctx, `SELECT used AND used_by=$2::uuid AND hash='abc' FROM upload_files WHERE id=$1`, upload.ID, sc.Account).Scan(&used); err != nil || !used {
		t.Fatalf("used %t %v", used, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s.DiscardPackageFiles(canceled, sc, append(in.Files, foreign, unused))
	for _, f := range []domain.PackageFile{foreign, upload, tool} {
		if b, err := objects.Read(ctx, f.Key, 5); err != nil || string(b) != "abc" {
			t.Fatalf("lost %q %v", f.Key, err)
		}
	}
	if _, err := objects.Read(ctx, unused.Key, 5); err == nil {
		t.Fatal("orphan after canceled request")
	}
}
