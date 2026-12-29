package repo_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestDraftTreeStorage(t *testing.T) {
	ctx := t.Context()
	s, sc := setup(t)
	s.Limits = domain.Limits{Entries: 20, Bytes: 512}
	s.Objects = blob.Local{Root: t.TempDir()}
	d, err := s.Create(ctx, sc, domain.Create{})
	if err != nil {
		t.Fatal(err)
	}
	md := *d.Files[0].ID
	payload := []byte{0, 1, 0, 2}
	tool, err := s.Upload(ctx, sc, "asset.bin", "application/octet-stream", payload)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	if err = s.Pool.QueryRow(ctx, "SELECT file_key FROM tool_files WHERE id=$1 AND tenant_id=$2", tool.ID, sc.Tenant).Scan(&key); err != nil {
		t.Fatal(err)
	}
	data, err := s.Objects.Read(ctx, key, 100)
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatal(err, data)
	}
	op := domain.Operation{Op: "upsert_tool_file", Path: "img/logo.bin", Tool: &tool.ID, Size: new(int64), Expected: &d.Updated}
	out, err := s.SaveTree(ctx, sc, d.ID, domain.Tree{}, &op)
	if err != nil || len(out.Files) != 3 || *out.Files[0].ID != md || *out.Files[2].Size != 4 || *out.Files[2].Tool != tool.ID {
		t.Fatal(out, err)
	}
	foreign := sc
	foreign.Tenant = uuid.NewString()
	x, err := s.Upload(ctx, foreign, "other.bin", "application/octet-stream", payload)
	if err != nil {
		t.Fatal(err)
	}
	op.Tool, op.Expected = &x.ID, nil
	if _, err = s.SaveTree(ctx, sc, d.ID, domain.Tree{}, &op); err == nil || err.(*domain.Failure).Code != "skill_file_payload_missing" {
		t.Fatal(err)
	}
	big, err := s.Upload(ctx, sc, "big.bin", "application/octet-stream", make([]byte, 513))
	if err != nil {
		t.Fatal(err)
	}
	op.Tool = &big.ID
	if _, err = s.SaveTree(ctx, sc, d.ID, domain.Tree{}, &op); err == nil || err.(*domain.Failure).Code != "skill_too_large" {
		t.Fatal(err)
	}
	before, err := s.Draft(ctx, sc, d.ID)
	if err != nil || len(before.Files) != 3 || *before.Files[2].Tool != tool.ID {
		t.Fatal(before, err)
	}
	text := "---\nname: new-name\ndescription: guide\n---\nDraft"
	tree := domain.Tree{Files: []domain.File{domain.TextFile(domain.Readme, "text/markdown", text)}}
	next, err := s.SaveTree(ctx, sc, d.ID, tree, nil)
	if err != nil || len(next.Files) != 1 || *next.Files[0].ID == md || next.Name != "new-name" || !next.Manual || next.Description != "guide" {
		t.Fatal(next, err)
	}
	if _, err = s.SaveTree(ctx, foreign, d.ID, tree, nil); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}

func TestSkillAtomicEdits(t *testing.T) {
	ctx := t.Context()
	s, sc, _ := packageStore(t)
	d, err := s.Create(ctx, sc, domain.Create{})
	if err != nil {
		t.Fatal(err)
	}
	readme := "---\nname: helper\ndescription: Describe\n---\nBody"
	content := "---\nname: secondary\n---\nDetails"
	edits := []domain.Change{{Op: "upsert_text", Path: "SKILL.md", Content: &readme}, {Op: "upsert_text", Path: "references/guide.md", Content: &content}}
	if _, err = s.ApplyPlan(ctx, sc, d, append(edits, domain.Change{Op: "mkdir", Path: "references/guide.md"})); err == nil {
		t.Fatal("conflicting operation committed")
	}
	current, err := s.Draft(ctx, sc, d.ID)
	if err != nil || current.Name != d.Name || len(current.Files) != 1 {
		t.Fatal(current, err)
	}
	out, err := s.ApplyPlan(ctx, sc, d, edits)
	if err != nil || out.Name != "helper" || len(out.Files) != 3 || *out.Files[2].Content != "Details" || *out.Files[0].ID != *d.Files[0].ID {
		t.Fatal(out, err)
	}
	var conflict *domain.Failure
	if _, err = s.ApplyPlan(ctx, sc, d, edits); !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatal(err)
	}
}
