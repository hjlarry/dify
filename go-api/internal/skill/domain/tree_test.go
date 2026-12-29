package domain

import (
	"strings"
	"testing"
)

func TestSkillTree(t *testing.T) {
	limits := Limits{Entries: 6, Bytes: 200}
	file := TextFile(Readme, "text/markdown", "abc")
	child := TextFile("docs/sub/file.txt", "text/plain", "世界")
	files, err := BuildTree([]File{file, child}, limits)
	if err != nil || len(files) != 4 || files[1].Path != "docs" || files[2].Path != "docs/sub" || *files[3].Size != 6 {
		t.Fatal(files, err)
	}
	d := Draft{Files: files}
	target := "new"
	next, err := d.Operation(Operation{Op: "rename", Path: "docs", Target: &target})
	if err != nil || next[3].Path != "new/sub/file.txt" || d.Files[3].Path != child.Path {
		t.Fatal(next, err)
	}
	d.Files = next
	next, err = d.Operation(Operation{Op: "delete", Path: target})
	if err != nil || len(next) != 1 {
		t.Fatal(next, err)
	}
	for _, v := range [][]File{
		{file, file}, {file, TextFile("SKILL.md/docs", "text/plain", "h")}, {child}, {file, TextFile("a/b/c/d/e/f", "text/plain", "")}, {file, TextFile("a", "text/plain", strings.Repeat("a", 201))},
	} {
		if _, err := BuildTree(v, limits); err == nil {
			t.Fatal(v)
		}
	}
	for _, op := range []Operation{{Op: "rename", Path: "new", Target: &child.Path}, {Op: "delete", Path: "missing"}, {Op: "upsert_text", Path: "f"}, {Op: "mkdir", Path: "new"}} {
		if op.Op == "rename" {
			to := "new/child"
			op.Target = &to
		}
		if _, err := d.Operation(op); err == nil {
			t.Error(op)
		}
	}
	d.Updated = 5
	_, err = d.Operation(Operation{Op: "upsert_text", Path: Readme, Expected: new(int64)})
	if err == nil || err.(*Failure).Details["current_file_content"] != "abc" {
		t.Fatal(err)
	}
	if len(d.Files) != 4 || d.Files[1].Path != "new" {
		t.Fatal("mutation")
	}
}

func TestDraftMetadataSync(t *testing.T) {
	d, err := NewDraft(Create{})
	if err != nil {
		t.Fatal(err)
	}
	input := "---\nname: " + d.Name + "\ndescription: guidance\n---\n# Cost Report"
	saved, err := d.SyncDraft(input)
	if err != nil || d.Name != "cost-report" || d.Display != "Cost Report" || d.Manual || !strings.Contains(saved, "name: cost-report\n") || !strings.Contains(saved, "display-name: Cost Report") {
		t.Fatal(saved, d, err)
	}
	if _, err = d.SyncDraft("---\nname: other\ndescription: new\n---"); err != nil || !d.Manual || d.Name != "other" || d.Description != "new" {
		t.Fatal(d, err)
	}
	bad := "---\nname: [invalid\n---"
	if got, err := d.SyncDraft(bad); err != nil || got != bad || d.Name != "other" {
		t.Fatal(d, err)
	}
}
