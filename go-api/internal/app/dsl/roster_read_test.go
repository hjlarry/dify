package dsl

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func TestReadAgentPackage(t *testing.T) {
	for flags := range 16 {
		d, a, data, l := sampleRoster(t, flags)
		var b bytes.Buffer
		if err := l.WriteAgentPackage(t.Context(), &b, d, a, data); err != nil {
			t.Fatal(err)
		}
		p, err := l.ReadAgentPackage(t.Context(), bytes.NewReader(b.Bytes()), int64(b.Len()))
		if err != nil || p == nil || len(p.InvalidSkills) != 0 || len(p.members) != len(data) {
			t.Fatal(flags, err)
		}
		for _, group := range [][]domain.AgentAsset{a.Files, a.Icons, a.Skills} {
			for _, item := range group {
				var got bytes.Buffer
				if err = p.CopyAsset(&got, item.ID); err != nil || !bytes.Equal(got.Bytes(), data[item.Key]) {
					t.Fatal(flags, item.ID, err)
				}
			}
		}
		if err = p.CopyAsset(io.Discard, "missing"); err == nil {
			t.Fatal("undeclared resource")
		}
	}
}

func TestAgentPackageDamage(t *testing.T) {
	d, a, data, l := sampleRoster(t, 15)
	var original bytes.Buffer
	if err := l.WriteAgentPackage(t.Context(), &original, d, a, data); err != nil {
		t.Fatal(err)
	}
	files, err := indexPackage(bytes.NewReader(original.Bytes()), int64(original.Len()), l.Bytes, l.Entries)
	if err != nil {
		t.Fatal(err)
	}
	read := func(edit func(*rosterIndex, agentObjects), limits AgentLimits) (*AgentArchive, error) {
		t.Helper()
		src := agentObjects{}
		for path, f := range files {
			b, err := readMember(f, MaxSize)
			if err != nil {
				t.Fatal(err)
			}
			src[path] = b
		}
		var m rosterIndex
		if err := Decode(src["manifest.yaml"], &m); err != nil {
			t.Fatal(err)
		}
		edit(&m, src)
		var err error
		src["manifest.yaml"], err = Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for path, content := range src {
			w, err := z.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Write(content); err != nil {
				t.Fatal(err)
			}
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		return limits.ReadAgentPackage(t.Context(), bytes.NewReader(b.Bytes()), int64(b.Len()))
	}
	for _, test := range []struct {
		edit   func(*rosterIndex, agentObjects)
		reason string
	}{
		{func(m *rosterIndex, src agentObjects) { m.Skills[0].SHA = strings.Repeat("0", 64) }, "checksum_mismatch"},
		{func(m *rosterIndex, src agentObjects) { m.Skills[0].Size++ }, "archive_integrity_failed"},
		{func(m *rosterIndex, src agentObjects) {
			item := &m.Skills[0]
			content := agentSkill(t, "different", 0)
			src[item.Path] = content
			item.Size, item.SHA = int64(len(content)), describe(item.Path, content).SHA
		}, "skill_name_mismatch"},
	} {
		p, err := read(test.edit, l)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.InvalidSkills) != 1 || p.InvalidSkills[a.Skills[0].ID] != test.reason || p.CopyAsset(io.Discard, a.Skills[0].ID) == nil || p.CopyAsset(io.Discard, a.Skills[1].ID) != nil {
			t.Fatal(p.InvalidSkills)
		}
	}
	for _, edit := range []func(*rosterIndex, agentObjects){
		func(m *rosterIndex, src agentObjects) { src["unknown"] = nil },
		func(m *rosterIndex, src agentObjects) { delete(src, m.Files[0].Path) },
		func(m *rosterIndex, src agentObjects) { m.Files[0].SHA = strings.Repeat("0", 64) },
		func(m *rosterIndex, src agentObjects) { m.Icons[0].SHA = strings.Repeat("0", 64) },
		func(m *rosterIndex, src agentObjects) { m.Skills[0].SHA = "BAD" },
		func(m *rosterIndex, src agentObjects) { m.Apps = append(m.Apps, m.Apps[0]) },
	} {
		if _, err = read(edit, l); !errors.Is(err, ErrPackage) {
			t.Fatal(err)
		}
	}
	if _, err = read(func(m *rosterIndex, src agentObjects) { src["signature.sig"] = []byte("optional") }, l); err != nil {
		t.Fatal(err)
	}
	if _, err = read(func(m *rosterIndex, src agentObjects) { src["signature.sig"] = make([]byte, 65537) }, l); !errors.Is(err, ErrAgentSize) {
		t.Fatal(err)
	}
	l.Bytes = 48 << 10
	_, err = read(func(m *rosterIndex, src agentObjects) {
		for i := range m.Skills {
			item := &m.Skills[i]
			b := agentSkill(t, item.Name, 30<<10)
			src[item.Path] = b
			item.Size, item.SHA = int64(len(b)), describe(item.Path, b).SHA
		}
	}, l)
	if !errors.Is(err, ErrAgentSize) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = l.ReadAgentPackage(ctx, bytes.NewReader(original.Bytes()), int64(original.Len())); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
