package transport_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

func packageWorkflow(t *testing.T, f *fixture) (string, string, string) {
	t.Helper()
	agent := f.call("POST", "/agent", `{"name":"Researcher"}`, 201)["id"].(string)
	root := "/agent/" + agent
	f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	f.call("POST", root+"/publish", "{}", 200)
	path := f.workflow("workflow")
	node := func(id string) string {
		return fmt.Sprintf(`{"id":%q,"data":{"type":"agent","agent_node_kind":"dify_agent","version":"2","title":%q,"agent_task":%q,"agent_binding":{"binding_type":"roster_agent","agent_id":%q}}}`, id, id, "Task "+id, agent)
	}
	graph := `{"nodes":[{"id":"start","data":{"type":"start"}},` + node("z") + "," + node("a") + `],"edges":[{"source":"start","target":"z"},{"source":"z","target":"a"}]}`
	f.call("POST", path+"/draft", `{"graph":`+graph+`,"features":{}}`, 200)
	f.call("POST", path+"/publish", "{}", 200)
	version := f.call("GET", path+"/publish", "", 200)["id"].(string)
	f.call("PUT", root+"/composer", composerBody(strings.Replace(configuredAgent, "chat", "later", 1)), 200)
	f.call("POST", root+"/publish", "{}", 200)
	return strings.TrimSuffix(path, "/workflows"), version, agent
}

func TestWorkflowAgentPackageExport(t *testing.T) {
	f := setup(t)
	root, version, agent := packageWorkflow(t, f)
	for _, q := range []string{"", "&workflow_id=" + version} {
		data := f.call("GET", root+"/export?format=yaml"+q, "", 200)["data"].(string)
		var doc domain.Document
		if err := dsl.Decode([]byte(data), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Agents) != 1 || strings.Contains(data, agent) || strings.Contains(data, "later") || !strings.Contains(data, "chat") {
			t.Fatal(data)
		}
		nodes := doc.Workflow.AgentNodes()
		if len(nodes) != 2 {
			t.Fatal(nodes)
		}
		for _, node := range nodes {
			b := node.Data["agent_binding"].(map[string]any)
			job := node.Data["agent_job"].(map[string]any)
			if b["binding_type"] != "roster_agent" || b["package_ref"] != "agent_1" || len(b) != 2 || job["workflow_prompt"] != "Task "+node.ID || job["session_generation"] == "" {
				t.Fatal(node)
			}
		}
	}
}
