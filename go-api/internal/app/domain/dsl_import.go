package domain

// PrepareWorkflowImport operates on the private YAML tree before decoding the
// import document. Keep app fields, unknown extensions and editor layout intact.
// The regular importer handles non-graph DSLs and other document-level errors.
func PrepareWorkflowImport(data map[string]any, targetMode string, draft *WorkflowDocument) []GraphIssue {
	mode := targetMode
	if mode == "" {
		mode = text(obj(data["app"])["mode"])
	}
	if mode != "workflow" && mode != "advanced-chat" {
		return nil
	}
	workflow := obj(data["workflow"])
	graph := obj(workflow["graph"])
	var refused []GraphIssue
	for _, issue := range CheckGraph(graph, mode) {
		if issue.Severity == "error" {
			refused = append(refused, issue)
		}
	}
	if len(refused) > 0 {
		return refused
	}
	nodes, _ := graph["nodes"].([]any)
	for _, raw := range nodes {
		node := obj(raw)
		if fields := obj(node["data"]); fields != nil {
			node["data"] = editorData(fields)
		}
	}
	if draft != nil {
		stored := map[string]bool{}
		for _, v := range draft.Environment {
			if v.Type == "secret" && v.ID != "" {
				stored[v.ID] = true
			}
		}
		variables, _ := workflow["environment_variables"].([]any)
		for _, entry := range variables {
			v := obj(entry)
			if v["value_type"] == "secret" && v["value"] == "" && stored[text(v["id"])] {
				v["value"] = Mask
			}
		}
	}
	return nil
}
