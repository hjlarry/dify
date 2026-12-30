package dsl

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentPackageAttachmentResolution(t *testing.T) {
	d, a, _, _ := sampleRoster(t, 15)
	p, err := d.Package()
	if err != nil {
		t.Fatal(err)
	}
	files, err := p.PlanAttachments(a)
	if err != nil || len(files) != 4 {
		t.Fatalf("plan %v %v", files, err)
	}
	tenant := uuid.NewString()
	for i := range files {
		f := &files[i]
		f.Size = 45
		f.Hash = "digest"
		if f.Asset.Scope == "workspace" {
			f.Invalid = "checksum_mismatch"
			continue
		}
		f.Allocate(tenant)
		prefix := "tools/"
		if f.IsUpload() {
			prefix = "upload_files/"
		}
		if !strings.HasPrefix(f.Key, prefix+tenant+"/") || strings.Contains(f.Key, f.Asset.ID) || strings.Contains(f.Key, "storage/") {
			t.Fatal(f.Key)
		}
	}
	d.Site = map[string]any{"icon_type": "image", "icon": files[0].Asset.ID}
	w, err := d.InstallAttachments(files)
	if err != nil || len(w) != 1 {
		t.Fatalf("warnings %v %v", w, err)
	}
	p, err = d.Package()
	if err != nil || len(p.Omitted)+len(p.WorkspaceSkills) != 0 {
		t.Fatalf("unresolved references %v %v", p, err)
	}
	for _, m := range []map[string]any{d.App, d.Site, p.Metadata} {
		if m["icon"] != files[0].ID {
			t.Fatal(m)
		}
	}
	raw, err := json.Marshal([]any{p.Soul, w})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{files[1].ID, files[3].ID, `"name":"workspace"`, `"file_id":""`, `"is_missing":true`, "skill_missing", "checksum_mismatch", "skills.s_000002", "doc.txt", "absent"} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("missing %q in %s", key, raw)
		}
	}
}
func TestAgentPackageAttachmentNameConflicts(t *testing.T) {
	d, a, _, _ := sampleRoster(t, 7)
	p, _ := d.Package()
	a.Skills[1].Name = a.Skills[0].Name
	if _, err := p.PlanAttachments(a); err == nil {
		t.Fatal("accepted shadowed workspace skill")
	}
	a.Skills[1].Name = "workspace"
	p.Soul["config_files"] = []any{map[string]any{"name": "../private", "file_id": a.Files[0].ID, "file_kind": "tool_file"}}
	if _, err := p.PlanAttachments(a); err == nil {
		t.Fatal("accepted path")
	}
}
