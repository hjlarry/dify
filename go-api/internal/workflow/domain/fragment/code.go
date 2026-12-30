package fragment

import (
	"maps"
)

// PythonSignature contains facts from parsing, never results of executing
// generated code. Only plain module-level def main nodes are entry points.
type PythonSignature struct {
	Valid          bool     `json:"valid"`
	Count          int      `json:"count"`
	PositionalOnly bool     `json:"positional_only"`
	Parameters     []string `json:"parameters"`
}

func (s PythonSignature) issue(op Operation) string {
	if !s.Valid {
		return "invalid Python syntax in the code node."
	}
	if s.Count != 1 || len(op.Fields) == 0 {
		return "code requires def main(...) and output fields."
	}
	names, inputs := map[string]bool{}, map[string]bool{}
	for _, n := range s.Parameters {
		names[n] = true
	}
	for _, v := range op.Inputs {
		inputs[v.Name] = true
	}
	if s.PositionalOnly || !maps.Equal(names, inputs) {
		return "code inputs do not match main arguments."
	}
	return ""
}
