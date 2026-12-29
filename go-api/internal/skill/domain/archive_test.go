package domain

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
)

var zipLimits = Limits{Entries: 10, Bytes: 4096, Archive: 4096}

const sampleMD = "---\nname: data-export\ndescription: Export 数据\nscratch: temporary\nmetadata:\n  author: P\n---\n\n  # Body\n"

func makePackage(t *testing.T, items ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for i := 0; i < len(items); i += 2 {
		w, err := z.Create(items[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(items[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSkillPackageImportAndArchive(t *testing.T) {
	binary := []byte{0, 1, 2, 255}
	z := makePackage(t, "__MACOSX/SKILL.md", "invalid", "README", "unrelated", "exp/", "",
		"exp/SKILL.md", strings.ReplaceAll(sampleMD, "\n", "\r\n"), "exp/.DS_Store", "data", "exp/empty/", "",
		"exp/img.ico", string(binary), "exp/examples/a.txt", "你好")
	p, err := ReadPackage(z, zipLimits)
	if err != nil || p.Display != "Data Export" || p.Description != "Export 数据" || !p.Manual || len(p.Files) != 4 || *p.Files[0].Content != sampleMD || !bytes.Equal(p.Payloads["img.ico"], binary) {
		t.Fatal(p, err)
	}
	p.Files[3].Tool = &p.ID
	p.Files, err = BuildTree(p.Files, zipLimits)
	if err != nil || len(p.Files) != 5 {
		t.Fatal(p.Files, err)
	}
	if err = p.PreparePublish(); err != nil {
		t.Fatal(err)
	}
	load := func(id string) ([]byte, error) {
		if id != p.ID {
			t.Fatal(id)
		}
		return binary, nil
	}
	archive, m, err := p.Archive(zipLimits, load)
	if err != nil || m.Name != "data-export" || len(m.Files) != 3 || m.Files[1].Size != 6 || m.Files[2].Hash != Digest(binary) {
		t.Fatal(m, err)
	}
	again, _, err := p.Archive(zipLimits, load)
	if err != nil || !bytes.Equal(archive, again) {
		t.Fatal(err)
	}
	v, err := VersionFiles(archive, zipLimits, "")
	if err != nil || len(v.Files) != 3 || v.Files[2].Tool != nil || *v.Files[2].Storage != "tool_file" || len(v.Payloads) != 0 {
		t.Fatal(v, err)
	}
	md := *v.Files[0].Content
	if strings.Contains(md, "scratch") || !strings.Contains(md, "author: P") || !strings.Contains(md, "display-name: Data Export") || !strings.HasSuffix(md, "---\n# Body\n") || Digest([]byte(md)) != m.Files[0].Hash {
		t.Fatal(md)
	}
	b, err := VersionFiles(archive, zipLimits, "img.ico")
	if err != nil || len(b.Files) != 1 || !bytes.Equal(b.Payloads["img.ico"], binary) {
		t.Fatal(b, err)
	}
	if imported, err := ReadPackage(archive, zipLimits); err != nil || imported.Name != p.Name || len(imported.Files) != 5 {
		t.Fatal(imported, err)
	}
}

func TestSkillPackageValidation(t *testing.T) {
	good := makePackage(t, Readme, sampleMD)
	damaged := bytes.Clone(good)
	damaged[bytes.Index(damaged, []byte(Readme))+len(Readme)+1] ^= 0xff
	tests := []struct {
		data   []byte
		limits Limits
		code   string
	}{
		{[]byte("invalid"), zipLimits, "invalid_skill_package"},
		{damaged, zipLimits, "invalid_skill_package"},
		{makePackage(t, "a/SKILL.md", sampleMD, "b/SKILL.md", sampleMD), zipLimits, "missing_skill_md"},
		{makePackage(t, Readme, sampleMD, "./SKILL.md", "bad"), zipLimits, "duplicate_file_path"},
		{makePackage(t, Readme, sampleMD, "../doc", "a"), zipLimits, "invalid_skill_path"},
		{makePackage(t, Readme, "\xff"), zipLimits, "invalid_skill_md"},
		{makePackage(t, Readme, "---\nname: a\n---\n"), zipLimits, "missing_skill_description"},
		{good, Limits{Entries: 2, Bytes: 2048, Archive: 50}, "archive_too_large"},
		{makePackage(t, Readme, sampleMD, ".DS_Store", ""), Limits{Entries: 1, Bytes: 2048, Archive: 4096}, "too_many_files"},
		{makePackage(t, Readme, sampleMD, ".DS_Store", strings.Repeat("0", 16384)), zipLimits, "skill_too_large"},
	}
	for _, tc := range tests {
		_, err := ReadPackage(tc.data, tc.limits)
		var f *Failure
		if !errors.As(err, &f) || f.Code != tc.code {
			t.Errorf("want %s got %v", tc.code, err)
		}
	}
	draft, err := NewDraft(Create{})
	if err != nil || draft.PreparePublish() == nil {
		t.Fatal(draft, err)
	}
	if _, _, err = draft.Archive(zipLimits, nil); err != nil {
		t.Fatal(err)
	}
}
