package fragment

import (
	"golang.org/x/text/cases"
	"strings"
)

const (
	linkLimit          = 32
	referenceLimit     = 32
	issueLimit         = 32
	variableLimit      = 64
	summaryOutputLimit = 16
	nodePageSize       = 20
)

func Bounded[T any](key string, items []T, limit int) Object {
	return Object{key: nonNil(items[:min(limit, len(items))]), "more": len(items) > limit}
}

func Paginate[T any](key string, items []T, offset, size int) Object {
	start := min(max(0, offset), len(items))
	end := min(len(items), start+size)
	var next any
	if end < len(items) {
		next = end
	}
	return Object{key: nonNil(items[start:end]), "total": len(items), "next_offset": next}
}

func adjacent(links []Link, id string) Object {
	near := make([]Link, 0, linkLimit+1)
	for _, l := range links {
		if l.Source == id || l.Target == id {
			near = append(near, l)
			if len(near) > linkLimit {
				break
			}
		}
	}
	return Bounded("links", near, linkLimit)
}

func matchesNode(query, kind string) func(string, string, string) bool {
	fold := cases.Fold()
	needle := fold.String(strings.TrimSpace(query))
	filter := fold.String(strings.TrimSpace(kind))
	return func(id, title, typ string) bool {
		return (filter == "" || filter == fold.String(typ)) && (needle == "" || strings.Contains(fold.String(id+" "+title+" "+typ), needle))
	}
}

func appendReferences(matches []Object, id string, refs [][]string, producer, output string) []Object {
	for _, path := range refs {
		if len(path) >= 2 && path[0] == producer && (output == "" || path[1] == output) {
			matches = append(matches, Object{"consumer": id, "selector": path})
			if len(matches) > referenceLimit {
				break
			}
		}
	}
	return matches
}

// Snapshot handles requests from clients supplying summaries without a
// complete graph. Missing producers can be outside this partial view.
type Snapshot struct {
	canvas Canvas
	chat   bool
	byID   map[string]Summary
	order  []string
}

func NewSnapshot(c Canvas, chat bool) *Snapshot {
	s := &Snapshot{canvas: c, chat: chat, byID: map[string]Summary{}}
	for _, n := range c.Nodes {
		if _, exists := s.byID[n.ID]; !exists {
			s.order = append(s.order, n.ID)
		}
		s.byID[n.ID] = n
	}
	return s
}

func (s *Snapshot) Inspect(id string, _ bool) Object {
	n, ok := s.byID[id]
	if !ok {
		return Object{"error": "Node unavailable in snapshot"}
	}
	r := adjacent(s.canvas.Links, id)
	r["node"] = n
	if s.canvas.FocusedID == id {
		r["settings"] = s.canvas.Settings
	}
	return r
}

func (s *Snapshot) Search(query, kind string, offset int) Object {
	match := matchesNode(query, kind)
	var matches []Object
	for _, n := range s.canvas.Nodes {
		if match(n.ID, n.Title, n.Kind) {
			matches = append(matches, Object{"id": n.ID, "type": n.Kind, "title": n.Title, "parent": n.Parent, "outputs": nonNil(n.Outputs[:min(len(n.Outputs), summaryOutputLimit)])})
		}
	}
	return Paginate("nodes", matches, offset, nodePageSize)
}

func (s *Snapshot) Variables(_ string, parent string) Object {
	var vars []Object
	if s.chat {
		vars = append(vars, Object{"selector": []string{"sys", "query"}, "type": "string", "source_type": "sys"})
	}
	for _, n := range s.canvas.Nodes {
		if parent != "" && n.Parent != "" && n.Parent != parent {
			continue
		}
		for _, out := range n.Outputs {
			vars = append(vars, Object{"selector": []string{n.ID, out}, "type": "unknown", "source_type": n.Kind})
			if len(vars) > variableLimit {
				return Bounded("variables", vars, variableLimit)
			}
		}
	}
	return Bounded("variables", vars, variableLimit)
}

func (s *Snapshot) Find(id, output string) Object {
	var matches []Object
	for _, key := range s.order {
		matches = appendReferences(matches, key, s.byID[key].References, id, output)
		if len(matches) > referenceLimit {
			break
		}
	}
	return Bounded("matches", matches, referenceLimit)
}

func (s *Snapshot) Validate() Object {
	var issues []Object
	for _, l := range s.canvas.Links {
		a, left := s.byID[l.Source]
		b, right := s.byID[l.Target]
		if left && right && a.Parent != b.Parent {
			issues = append(issues, Object{"cross_scope_link": l})
			if len(issues) > issueLimit {
				return Bounded("snapshot_issues", issues, issueLimit)
			}
		}
	}
	for _, id := range s.order {
		n := s.byID[id]
		for _, path := range n.References {
			if len(path) < 2 {
				continue
			}
			producer, ok := s.byID[path[0]]
			if !ok && !global(path[0]) && path[0] != "rag" {
				issues = append(issues, Object{"producer_outside_snapshot": path, "consumer": id})
			} else if producer.Parent != "" && producer.Parent != n.Parent && producer.Parent != id {
				issues = append(issues, Object{"child_reference_outside_container": path, "consumer": id})
			}
			if len(issues) > issueLimit {
				return Bounded("snapshot_issues", issues, issueLimit)
			}
		}
	}
	return Bounded("snapshot_issues", issues, issueLimit)
}
