package domain

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type TraceNode struct {
	Execution                                        string // Graph execution UUID, distinct from the database row ID.
	Index                                            int64
	Elapsed                                          float64
	ID, Workflow, Node, Type, Title, Status, Failure string
	Predecessor, ToolParent                          string
	Start, End                                       time.Time
	Inputs, Process, Outputs, Metadata               map[string]any
}

type traceNodeKey struct{ workflow, tool, invocation, node string }

func (n TraceNode) key(node string) traceNodeKey {
	invocation, _ := n.Process["workflow_tool_invocation_id"].(string)
	return traceNodeKey{n.Workflow, n.ToolParent, invocation, node}
}

type traceWrapper struct {
	ID, Kind, Parent, Index string
	Start, End              time.Time
	Failed                  bool
}

var traceIndexPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

func traceIndex(v any) string {
	switch x := v.(type) {
	case string:
		if traceIndexPattern.MatchString(x) {
			return x
		}
	case int:
		if x >= 0 {
			return strconv.Itoa(x)
		}
	case json.Number:
		if i, err := x.Int64(); err == nil && i >= 0 {
			return strconv.FormatInt(i, 10)
		}
	}
	return ""
}

// A node ID is only unique within a single tool invocation. Repeated
// executions inside a container cannot safely be guessed from node ID alone.
func traceHierarchy(nodes []TraceNode) (map[string]string, []traceWrapper) {
	byNode := make(map[traceNodeKey]string, len(nodes))
	for _, n := range nodes {
		key := n.key(n.Node)
		if id, seen := byNode[key]; seen && id != n.ID {
			byNode[key] = ""
		} else {
			byNode[key] = n.ID
		}
	}
	parents := make(map[string]string, len(nodes))
	for _, n := range nodes {
		var parent string
		if n.Predecessor != "" {
			parent = byNode[n.key(n.Predecessor)]
		}
		for _, key := range []string{"iteration_id", "loop_id"} {
			if parent != "" {
				break
			}
			if node, ok := n.Metadata[key].(string); ok {
				parent = byNode[n.key(node)]
			}
		}
		if parent == "" {
			parent = n.ToolParent
		}
		if parent != "" && parent != n.ID {
			parents[n.ID] = parent
		}
	}
	detachTraceCycles(parents)

	groups := map[string]*traceWrapper{}
	for _, n := range nodes {
		for _, kind := range []string{"iteration", "loop"} {
			container, ok := n.Metadata[kind+"_id"].(string)
			if !ok {
				continue
			}
			index := traceIndex(n.Metadata[kind+"_index"])
			id := byNode[n.key(container)]
			if id == "" || id == n.ID || index == "" {
				continue
			}
			key := kind + ":" + id + ":" + index
			parents[n.ID] = key
			w := groups[key]
			if w == nil {
				w = &traceWrapper{ID: key, Kind: kind, Parent: id, Index: index, Start: n.Start, End: n.End}
				groups[key] = w
			}
			if n.Start.Before(w.Start) {
				w.Start = n.Start
			}
			if n.End.After(w.End) {
				w.End = n.End
			}
			w.Failed = w.Failed || n.Status == "failed"
			break
		}
	}
	wrappers := make([]traceWrapper, 0, len(groups))
	for _, w := range groups {
		wrappers = append(wrappers, *w)
	}
	slices.SortFunc(wrappers, func(a, b traceWrapper) int { return strings.Compare(a.ID, b.ID) })
	return parents, wrappers
}

// Detach only the cycle itself. Descendants can still attach to a detached
// execution, which will be emitted directly under the workflow.
func detachTraceCycles(parents map[string]string) {
	done := map[string]bool{}
	for start := range parents {
		if done[start] {
			continue
		}
		pos := map[string]int{}
		var path []string
		for id := start; id != "" && !done[id]; id = parents[id] {
			if i, seen := pos[id]; seen {
				for _, cycle := range path[i:] {
					delete(parents, cycle)
				}
				break
			}
			pos[id] = len(path)
			path = append(path, id)
		}
		for _, id := range path {
			done[id] = true
		}
	}
}
