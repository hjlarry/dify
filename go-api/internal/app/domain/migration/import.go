package migration

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Resolve the ID recorded by the graph, not just the optional ID in tools.
// Older exports have only provider_name on the API declaration.
type References struct {
	API  map[string][]string
	uses []usage
}
type usage struct{ provider, label string }

func (r *References) Scan(row, doc Resource) {
	if r.API == nil {
		r.API = map[string][]string{}
	}
	for _, d := range Discover(doc) {
		if d.Kind == API && d.Name != "" {
			r.API[d.Name] = append(r.API[d.Name], d.ID)
		}
	}
	app := cmp.Or(text(row["name"]), text(row["id"]), "unknown workflow")
	visitConfigs(doc, func(node, config Resource, source string) {
		dep := dependency(config, source)
		if dep.Kind != MCP || dep.ID == "" {
			return
		}
		label := cmp.Or(text(config["tool_name"]), text(config["tool"]), text(config["name"]), text(node["id"]), "unknown tool")
		r.uses = append(r.uses, usage{dep.ID, app + " / " + label})
	})
}

func (r References) MissingMCP(id, name string) string {
	var labels []string
	seen := map[string]bool{}
	for _, u := range r.uses {
		if (u.provider == id || u.provider == name) && !seen[u.label] {
			labels = append(labels, u.label)
			seen[u.label] = true
		}
	}
	msg := "missing in target tenant"
	if len(labels) > 0 {
		msg += "; referenced by " + strings.Join(labels, "; ")
	}
	return msg + "; configure it manually before running the workflow."
}

type Mapping struct{ Kind, Name, Source, Target string }
type ImportResult struct {
	Target                      Target
	Report                      Report
	CreatedTokens, ReusedTokens int
	IDs                         map[string]string
	details                     map[string]Mapping
}

func (r *ImportResult) Map(kind, name, destination string, sources ...string) {
	if r.IDs == nil {
		r.IDs = map[string]string{}
		r.details = map[string]Mapping{}
	}
	for _, source := range sources {
		if source != "" {
			r.IDs[source] = destination
			r.details[source] = Mapping{kind, name, source, destination}
		}
	}
}

func (r ImportResult) Mappings() []Mapping {
	return slices.SortedFunc(maps.Values(r.details), func(a, b Mapping) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Source, b.Source))
	})
}

func (o Options) Action(kind, name, existing string) (string, error) {
	if existing == "" {
		return "created", nil
	}
	switch o.Conflict {
	case "skip":
		return "skipped", nil
	case "update":
		return "updated", nil
	default:
		return "", fmt.Errorf("%s %q already exists and conflict_strategy=fail", kind, name)
	}
}
