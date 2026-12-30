package dsl

import (
	"archive/zip"
	"bytes"
	"fmt"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func sampleAppPackage(t *testing.T, count int) (domain.Document, domain.AppAssets, agentObjects, AgentLimits) {
	t.Helper()
	_, _, storage, l := sampleRoster(t, 15)
	kind, icon := "image", "original"
	meta := domain.Metadata{Name: "Example", Mode: "workflow", Icon: &icon, IconType: &kind}
	uploads := map[string]domain.AgentPackageFile{icon: {Key: "storage/icons/img", Extension: "svg"}, "doc": {Key: "storage/doc", MIME: "text/plain"}}
	src := domain.AppPackageSource{Document: domain.Document{Version: domain.DSLVersion, Kind: "app", App: meta, Site: map[string]any{"title": "Demo", "icon_type": kind, "icon": icon}, Dependencies: []map[string]any{}, Workflow: &domain.WorkflowDocument{Graph: map[string]any{"edges": []any{}}, Features: map[string]any{}}}, Icons: uploads}
	var nodes []any
	for i := range count {
		ref := fmt.Sprintf("agent_%d", i+1)
		nodes = append(nodes, map[string]any{"id": ref, "data": map[string]any{"type": "agent", "version": "2", "agent_node_kind": "dify_agent", "agent_binding": map[string]any{"binding_type": "inline_agent", "package_ref": ref}, "agent_job": map[string]any{"workflow_prompt": "Hello"}}})
		src.Agents = append(src.Agents, domain.WorkflowAgentSource{Ref: ref, AgentPackageSource: domain.AgentPackageSource{
			Metadata: domain.AgentMetadata{Metadata: meta}, Uploads: uploads, ToolFiles: map[string]domain.AgentPackageFile{"skill": {Key: "storage/config.zip"}},
			WorkspaceSkills: []domain.PackageSkill{{Name: "workspace", Key: "storage/workspace.zip"}},
			Soul:            `{"config_skills":[{"name":"config","file_id":"skill"}],"config_files":[{"name":"doc.txt","file_id":"doc","file_kind":"upload_file"}]}`,
		}})
	}
	src.Document.Workflow.Graph["nodes"] = nodes
	d, a, err := src.Collect()
	if err != nil {
		t.Fatal(err)
	}
	return d, a, storage, l
}

func TestAppPackageResources(t *testing.T) {
	d, a, storage, l := sampleAppPackage(t, 2)
	if len(a.Icons) != 1 || *d.App.Icon != "i_000001" || d.Site["icon"] != *d.App.Icon || a.Agents["agent_1"].Skills[1].ID != "s_000003" || a.Agents["agent_2"].Skills[0].ID != "s_000002" {
		t.Fatal(a)
	}
	var out bytes.Buffer
	if err := l.WriteAppPackage(t.Context(), &out, d, a, storage); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil || len(z.File) != 9 {
		t.Fatal(err)
	}
	other := a.Agents["agent_2"]
	dup := other
	dup.Skills = []domain.AgentAsset{other.Skills[0], a.Agents["agent_1"].Skills[1]}
	a.Agents["agent_2"] = dup
	if err = l.WriteAppPackage(t.Context(), &out, d, a, storage); err == nil {
		t.Fatal("accepted shared resource ID across groups")
	}
	a.Agents["agent_2"] = other
	delete(a.Agents, "agent_1")
	if err = l.WriteAppPackage(t.Context(), &out, d, a, storage); err == nil {
		t.Fatal("accepted unowned resources")
	}
}
