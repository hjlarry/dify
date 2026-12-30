package fragment

import (
	"slices"
	"strings"
	"testing"
)

func TestTaskFiles(t *testing.T) {
	f := NewTaskFiles(Canvas{FocusedID: "中文"})
	if paths := f.List(); len(paths) != 9 || !slices.IsSorted(paths) || !strings.Contains(f.Read("/canvas.json", 0), "中文") {
		t.Fatal(paths)
	}
	for _, path := range f.List() {
		if value := f.Read(path, 0); value == "" || value == FileUnavailable || f.Read(path, -1) != FileUnavailable || f.Read(path, 1<<30) != "" {
			t.Fatal(path)
		}
		if f.Write(path, "x") == FileSaved {
			t.Fatal(path)
		}
	}
	for _, bad := range []string{"/scratch/.hidden", "/scratch/../canvas.json", "/scratch/a/../../secret", "/scratch/" + strings.Repeat("a", 65), "/scratch/x\n", "/etc/hosts"} {
		if f.Write(bad, "x") == FileSaved || f.Read(bad, 0) != FileUnavailable {
			t.Fatal(bad)
		}
	}
	const path = "/scratch/calc.md"
	if f.Write(path, strings.Repeat("🌊", 4096)) != FileSaved || f.Read(path, 4095) != "🌊" || f.Write("/scratch/a", "x") == FileSaved {
		t.Fatal("byte cap or unicode offset")
	}
	if f.Write(path, strings.Repeat("a", 8192)+"end") != FileSaved || len(f.Read(path, 0)) != 8192 || f.Read(path, 8192) != "end" {
		t.Fatal("window")
	}
	for _, name := range strings.Split("1234567", "") {
		if f.Write("/scratch/"+name, "x") != FileSaved {
			t.Fatal(name)
		}
	}
	if f.Write("/scratch/8", "") == FileSaved || f.Write(path, "new") != FileSaved || NewTaskFiles(Canvas{}).Read(path, 0) != FileUnavailable {
		t.Fatal("file cap or session isolation")
	}
	clear(f)
	if len(f.List()) != 0 || f.Read(path, 0) != FileUnavailable {
		t.Fatal("cleared session")
	}
}
