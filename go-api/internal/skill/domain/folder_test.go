package domain

import (
	"errors"
	"testing"
)

func TestSkillFolder(t *testing.T) {
	files := map[string][]byte{Readme: []byte(sampleMD), "e\u0301.txt": []byte("decomposed"), "__MACOSX/.DS_Store": nil}
	z, err := PackFolder(files, zipLimits)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ReadPackage(z, zipLimits)
	if err != nil || len(p.Files) != 2 || p.Files[1].Path != "é.txt" {
		t.Fatal(p, err)
	}
	for raw, reason := range map[string]string{"É.txt": "case_clash", "skill.md": "case_clash", "a/../b": "unsafe_segment", "a//b": "unsafe_segment", "test\\path": "unsafe_character", "/bin": "absolute", "": "empty"} {
		files[raw] = nil
		_, err := PackFolder(files, zipLimits)
		var issue *FolderPathError
		if !errors.As(err, &issue) || issue.Reason != reason {
			t.Fatal(raw, err)
		}
		delete(files, raw)
	}
	one := map[string][]byte{"x": {0}}
	l := Limits{Entries: 1, Archive: 121}
	if _, err = PackFolder(one, l); err != nil {
		t.Fatal(err)
	}
	l.Archive--
	if _, err = PackFolder(one, l); err == nil {
		t.Fatal("accepted excess ZIP metadata")
	}
}
