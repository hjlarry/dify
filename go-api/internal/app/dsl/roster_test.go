package dsl

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

type agentObjects map[string][]byte

func (o agentObjects) Stream(_ context.Context, key string) (io.ReadCloser, int64, error) {
	data, ok := o[key]
	if !ok {
		return nil, 0, errors.New("missing object")
	}
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func agentSkill(t *testing.T, name string, padding int) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	f, err := z.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprintf(f, "---\nname: %s\ndescription: Skill test\n---\nRead me.\n", name); err != nil {
		t.Fatal(err)
	}
	if padding > 0 {
		f, err = z.Create("more.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, strings.Repeat("a", padding)); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sampleRoster(t *testing.T, flags int) (domain.AgentDocument, domain.AgentAssets, agentObjects, AgentLimits) {
	t.Helper()
	var assets domain.AgentAssets
	data := agentObjects{}
	fields := []string{}
	src := domain.AgentPackageSource{Metadata: domain.AgentMetadata{Metadata: domain.Metadata{Name: "小助手"}}, Uploads: map[string]domain.AgentPackageFile{}, ToolFiles: map[string]domain.AgentPackageFile{}}
	app := map[string]any{"name": "Example", "mode": "agent", "description": "", "use_icon_as_answer_icon": false}
	if flags&1 != 0 {
		data["storage/config.zip"] = agentSkill(t, "config", 0)
		fields = append(fields, `"config_skills":[{"name":"config","file_id":"tenant-skill"}]`)
		src.ToolFiles["tenant-skill"] = domain.AgentPackageFile{Key: "storage/config.zip"}
	}
	if flags&2 != 0 {
		data["storage/workspace.zip"] = agentSkill(t, "workspace", 0)
		src.WorkspaceSkills = []domain.PackageSkill{{Name: "workspace", Priority: 3, Key: "storage/workspace.zip"}}
	}
	if flags&4 != 0 {
		data["storage/doc"] = []byte("File content")
		fields = append(fields, `"config_files":[{"file_kind":"upload_file","file_id":"tenant-document","name":"doc.txt"},{"file_kind":"tool_file","is_missing":true,"name":"absent"}]`)
		src.Uploads["tenant-document"] = domain.AgentPackageFile{Key: "storage/doc", MIME: "text/plain"}
	}
	if flags&8 != 0 {
		data["storage/icons/img"] = []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"></svg>`)
		it, id := "image", "tenant-icon"
		app["icon_type"], app["icon"] = it, id
		src.Metadata.IconType, src.Metadata.Icon = &it, &id
		src.Uploads[id] = domain.AgentPackageFile{Key: "storage/icons/img", Extension: "svg"}
	}
	src.Soul = "{" + strings.Join(fields, ",") + "}"
	pkg, err := src.Portable(&assets)
	if err != nil {
		t.Fatal(err)
	}
	if err = pkg.CollectWorkspaceSkills(src.WorkspaceSkills, &assets); err != nil {
		t.Fatal(err)
	}
	if err = assets.CollectIcon(app, src.Uploads); err != nil {
		t.Fatal(err)
	}
	doc := domain.AgentDocument{Version: domain.DSLVersion, Kind: "app", App: app, Agent: domain.AgentPackageReference{PackageRef: "agent_1"}, Packages: map[string]domain.AgentPackage{"agent_1": pkg}, Dependencies: []map[string]any{}}
	return doc, assets, data, AgentLimits{Bytes: 1 << 20, Document: 128 << 10, Entries: 20, Image: 1000, Skill: skill.Limits{Entries: 10, Readme: 1024, Bytes: 4 << 20, Archive: 64 << 10}}
}

func TestAgentPackageWriter(t *testing.T) {
	for i := range 16 {
		d, a, store, l := sampleRoster(t, i)
		var out bytes.Buffer
		if err := l.WriteAgentPackage(t.Context(), &out, d, a, store); err != nil {
			t.Fatal(i, err)
		}
		r, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
		if err != nil || len(r.File) != len(store)+2 {
			t.Fatal(i, err)
		}
		members := map[string][]byte{}
		for _, file := range r.File {
			if file.Method != zip.Store {
				t.Fatal("unexpected compression")
			}
			b, err := readMember(file, MaxSize)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte("storage/")) || bytes.Contains(b, []byte("tenant-")) {
				t.Fatal("leaked workspace path")
			}
			members[file.Name] = b
		}
		var idx rosterIndex
		if err := Decode(members["manifest.yaml"], &idx); err != nil || idx.Format != rosterFormat || idx.Version != 1 || len(idx.Apps) != 1 || idx.Apps[0] != describe("app.yaml", members["app.yaml"]) {
			t.Fatal(i, idx, err)
		}
		for _, file := range append(append(idx.Skills, idx.Files...), idx.Icons...) {
			b := members[file.Path]
			if int64(len(b)) != file.Size || describe(file.Path, b).SHA != file.SHA {
				t.Fatal(i, file.Path)
			}
		}
		for _, group := range [][]domain.AgentAsset{a.Skills, a.Files, a.Icons} {
			for _, asset := range group {
				if !bytes.Equal(members[asset.Path], store[asset.Key]) {
					t.Fatal("rewrote input", asset.Path)
				}
			}
		}
	}
}

func TestAgentPackageBudgets(t *testing.T) {
	d, a, data, limits := sampleRoster(t, 15)
	write := func(l AgentLimits) error { return l.WriteAgentPackage(t.Context(), io.Discard, d, a, data) }
	for _, reduce := range []func(*AgentLimits){
		func(l *AgentLimits) { l.Entries = 5 }, func(l *AgentLimits) { l.Bytes = 8 }, func(l *AgentLimits) { l.Image = 1 },
		func(l *AgentLimits) { l.Document = 20 }, func(l *AgentLimits) { l.Skill.Archive = 1 },
	} {
		l := limits
		reduce(&l)
		if !errors.Is(write(l), ErrAgentSize) {
			t.Fatal("limit not enforced")
		}
	}
	var out bytes.Buffer
	if err := limits.WriteAgentPackage(t.Context(), &out, d, a, data); err != nil {
		t.Fatal(err)
	}
	// The ZIP index and headers count even when every member fits individually.
	l := limits
	l.Bytes = int64(out.Len() - 1)
	if !errors.Is(write(l), ErrAgentSize) {
		t.Fatal("oversize archive")
	}
	data["storage/config.zip"] = agentSkill(t, "config", 600<<10)
	data["storage/workspace.zip"] = agentSkill(t, "workspace", 600<<10)
	if !errors.Is(write(limits), ErrAgentSize) {
		t.Fatal("aggregate expanded skill bytes")
	}
	data["storage/config.zip"] = agentSkill(t, "other", 0)
	if write(limits) == nil {
		t.Fatal("accepted another skill name")
	}
	delete(data, "storage/config.zip")
	if write(limits) == nil {
		t.Fatal("missing asset")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := limits.WriteAgentPackage(ctx, io.Discard, d, a, data); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
