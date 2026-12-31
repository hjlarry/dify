package domain

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestAgentArchive(t *testing.T) {
	l := zipLimits
	l.Readme = 1024
	orig := makePackage(t, "other.txt", "ignored", "pkg/SKILL.md", strings.ReplaceAll(sampleMD, "\n", "\r\n"), "pkg/assets/X.txt", "binary\x00\xff", "pkg/scripts/é.py", "ok")
	data := bytes.ReplaceAll(bytes.ReplaceAll(orig, []byte("X.txt"), []byte("\x82.txt")), []byte("é.py"), []byte("\xffa.py"))
	p, err := l.AgentArchive(data, "bundle.SKILL", "data-export")
	if err != nil || p.Name != "data-export" || p.Description != "Export 数据" || p.Hash != Digest(p.Data) {
		t.Fatal(err, p.Name)
	}
	z, err := zip.NewReader(bytes.NewReader(p.Data), int64(len(p.Data)))
	if err != nil || len(z.File) != 3 {
		t.Fatal(err)
	}
	for i, name := range []string{"SKILL.md", "assets/é.txt", "scripts/\ufffda.py"} {
		f := z.File[i]
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || f.Name != name || string(b) != []string{sampleMD, "binary\x00\xff", "ok"}[i] {
			t.Fatal(err, f.Name, string(b))
		}
	}
	if numeric, err := l.AgentArchive(makePackage(t, Readme, "---\nname: 2024\ndescription: 42\n---"), "x.zip", "2024"); err != nil || numeric.Description != "42" {
		t.Fatal(numeric.Name, err)
	}
	if second, e := l.AgentArchive(p.Data, "normalized.zip", ""); e != nil || second.Hash != p.Hash {
		t.Fatal("unstable archive", e)
	}
	if _, err = l.AgentArchive(data, "bundle.zip", "wrong"); err == nil {
		t.Fatal("name drift")
	}
	central := bytes.Index(orig, []byte("PK\x01\x02"))
	mismatched := bytes.Clone(orig)
	copy(mismatched[central:], data[central:])
	if _, err = l.AgentArchive(mismatched, "x.zip", ""); err == nil {
		t.Fatal("mismatched local and central paths")
	}
}

func TestAgentArchiveErrors(t *testing.T) {
	l := zipLimits
	l.Readme = 2000
	for _, tc := range []struct {
		inputs []string
		code   string
	}{
		{[]string{"readme", ""}, "missing_skill_md"},
		{[]string{Readme, sampleMD, "../x", ""}, "unsafe_path"},
		{[]string{Readme, sampleMD, "a/x", "", "a/./x", ""}, "duplicate_member_path"},
		{[]string{"a/SKILL.md", sampleMD, "b/SKILL.md", sampleMD}, "files_outside_skill_root"},
		{[]string{"a/b/SKILL.md", sampleMD, "a/test", ""}, "files_outside_skill_root"},
		{[]string{Readme, "\xff"}, "skill_md_not_utf8"},
		{[]string{Readme, ""}, "empty_skill_md"},
		{[]string{Readme, "---\n: : : not yaml\n---\n"}, "invalid_frontmatter"},
		{[]string{Readme, "# No header"}, "missing_skill_name"},
		{[]string{Readme, "---\nname: word\n---"}, "missing_skill_description"},
		{[]string{Readme, strings.Replace(sampleMD, "data-export", "data--export", 1)}, "invalid_skill_name"},
		{[]string{Readme, strings.Replace(sampleMD, "Export 数据", strings.Repeat("x", 1025), 1)}, "invalid_skill_description"},
		{[]string{Readme, strings.Repeat("x", 2001)}, "skill_md_too_large"},
	} {
		_, err := l.AgentArchive(makePackage(t, tc.inputs...), "z.zip", "")
		var f *Failure
		if !errors.As(err, &f) || f.Code != tc.code {
			t.Errorf("want %s got %v", tc.code, err)
		}
	}
}

func TestAgentArchiveInspection(t *testing.T) {
	l := zipLimits
	l.Readme = 1024
	readme := strings.ReplaceAll(sampleMD, "\n", "\r\n")
	data := makePackage(t, "outside.txt", "outside", "agent/SKILL.md", readme, "agent/a.txt", "inside")
	name, n, err := l.InspectAgentArchive(data, "one.zip")
	if err != nil || name != "data-export" || n != int64(len(readme)+len("outsideinside")) {
		t.Fatal(name, n, err)
	}
	l.Bytes = n - 1
	if _, _, err = l.InspectAgentArchive(data, "one.zip"); err == nil {
		t.Fatal("files outside the root must count against the limit")
	}
	if _, _, err = l.InspectAgentArchive([]byte("broken"), "one.zip"); err == nil {
		t.Fatal("invalid archive")
	}
}
