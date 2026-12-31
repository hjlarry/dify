package migration

import "cmp"

type Item struct {
	Kind, ID, Status, Message string
}

type Report []Item

func (r *Report) Add(kind, id, status, message string) {
	*r = append(*r, Item{kind, id, status, message})
}

func (d Dependency) Description() string {
	kind := d.Kind
	if kind == WorkflowTool {
		kind = "workflow"
	}
	label := kind + " " + cmp.Or(d.Name, d.ID)
	if d.Name != "" && d.ID != "" && d.Name != d.ID {
		label += ": " + d.ID
	}
	return label
}

func (d Dependency) Instruction() string {
	switch d.Kind {
	case MCP:
		return "Configure MCP provider manually in the target tenant unless exporting with secrets enabled."
	case Plugin:
		return "Ensure the built-in or plugin tool exists in the target environment."
	default:
		return "Dependency metadata only; ensure the resource exists in the target environment."
	}
}
