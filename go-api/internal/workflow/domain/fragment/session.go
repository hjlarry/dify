package fragment

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type canvasView interface {
	Inspect(string, bool) Object
	Search(string, string, int) Object
	Variables(string, string) Object
	Find(string, string) Object
	Validate() Object
}

// Session belongs to one request. Newly discovered models and packages
// become eligible only for subsequent edits of the same canvas.
type Session struct {
	snapshot   *Snapshot
	editor     *Editor
	view       canvasView
	files      TaskFiles
	catalog    Catalog
	Resolver   Resolver
	staged     []Operation
	cumulative Plan
	outline    []string
}

func NewSession(r Request, opts EditorOptions, resolver Resolver) (*Session, error) {
	snapshot := NewSnapshot(r.Canvas, opts.Chat)
	resolver.Models = maps.Clone(resolver.Models)
	if resolver.Models == nil {
		resolver.Models = map[Model]bool{}
	}
	if opts.Model.Provider != "" && opts.Model.Name != "" {
		resolver.Models[opts.Model] = true
	}
	resolver.Packages = slices.Clone(resolver.Packages)
	s := &Session{snapshot: snapshot, view: snapshot, files: NewTaskFiles(r.Canvas), catalog: opts.Catalog, Resolver: resolver, cumulative: emptyPlan()}
	if r.Draft != nil {
		opts.Available = r.Types
		e, err := NewEditor(*r.Draft, opts)
		if err != nil {
			return nil, err
		}
		s.editor = e
		s.view = e
	}
	s.Resolver.ExistingType = s.existingType
	return s, nil
}

func (s *Session) existingType(key string) string {
	if s.editor != nil {
		if kind := s.editor.ExistingType(key); kind != "" {
			return kind
		}
	}
	return s.snapshot.byID[key].Kind
}

func (s *Session) Close()     { clear(s.files) }
func (s *Session) Count() int { return len(s.staged) }

func Integer(arg any) int {
	n, _ := strconv.Atoi(fmt.Sprint(arg))
	return n
}

func (s *Session) Lookup(name string, args Object) (any, bool) {
	id := text(args["node_id"])
	offset := Integer(args["offset"])
	switch name {
	case "inspect_node":
		return s.view.Inspect(id, args["include_config"] == true), true
	case "search_nodes":
		return s.view.Search(text(args["query"]), text(args["node_type"]), offset), true
	case "list_available_variables":
		return s.view.Variables(id, text(args["parent"])), true
	case "find_references":
		return s.view.Find(id, text(args["output"])), true
	case "validate_workflow":
		return s.view.Validate(), true
	case "describe_node_type":
		return s.catalog.Describe(text(args["node_type"])), true
	case "list_files":
		return s.files.List(), true
	case "read_file":
		return s.files.Read(text(args["path"]), offset), true
	case "write_file":
		return s.files.Write(text(args["path"]), text(args["content"])), true
	}
	return nil, false
}

func (s *Session) Accept(group []Operation) (Plan, []string, error) {
	delta, err := s.Resolver.Resolve(group, len(s.staged))
	if err != nil {
		return Plan{}, nil, err
	}
	if s.editor != nil {
		if err := s.editor.Apply(delta.Operations); err != nil {
			return Plan{}, nil, err
		}
		changes := s.editor.Changes(false)
		s.cumulative.Changes = &changes
	}
	s.staged = append(s.staged, group...)
	s.cumulative.Operations = append(s.cumulative.Operations, delta.Operations...)
	for _, dep := range delta.Dependencies {
		idx := slices.IndexFunc(s.cumulative.Dependencies, func(d Dependency) bool { return d.Plugin == dep.Plugin })
		if idx < 0 {
			s.cumulative.Dependencies = append(s.cumulative.Dependencies, dep)
		} else {
			s.cumulative.Dependencies = slices.Clone(s.cumulative.Dependencies)
			s.cumulative.Dependencies[idx] = dep
		}
	}
	var outline []string
	for _, op := range group {
		kind := op.Kind
		if nativeConfig(kind) {
			kind = op.NodeType
		}
		switch kind {
		case "input":
			outline = append(outline, "start")
		case "llm", "tool", "code", "iteration", "loop", "end", "answer":
			outline = append(outline, kind)
		}
	}
	if len(outline) > 0 {
		s.outline = append(s.outline, outline...)
		s.outline = s.outline[max(0, len(s.outline)-6):]
		outline = slices.Clone(s.outline)
	}
	return s.cumulative, outline, nil
}

func (s *Session) Finish(args string, needsRepair bool) (Plan, error) {
	spec, err := Arguments("final_result", args)
	if err != nil {
		return Plan{}, err
	}
	if question := text(spec["clarification"]); question != "" {
		answer := emptyPlan()
		answer.Clarification = question
		return answer, nil
	}
	if needsRepair {
		return Plan{}, errtext.New("Correct the rejected operation or ask for clarification.")
	}
	if len(s.staged) == 0 {
		return Plan{}, errtext.New("No edits were emitted yet. Emit the required canvas edits before calling final_result, or pass a clarification question.")
	}
	final, err := s.Resolver.Resolve(s.staged, 0)
	if err != nil {
		return Plan{}, err
	}
	if s.editor != nil {
		if issues := s.editor.Issues(); len(issues) > 0 {
			return Plan{}, errors.New(shortMessage("Fix the current draft, then finish again: "+strings.Join(issues, "; "), 2000))
		}
		changes := s.editor.Changes(true)
		final.Changes = &changes
	} else if issue := s.snapshot.completionIssue(final.Operations); issue != "" {
		return Plan{}, errors.New(issue)
	}
	return final, nil
}
