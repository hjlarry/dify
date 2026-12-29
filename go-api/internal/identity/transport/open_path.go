package transport

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// The 1.21.1 path converter permits slashes in provider and plugin IDs.
// ServeMux only accepts a multi-segment wildcard at the end of a path.
// Dispatch the remaining suffix before running the selected operation's guards.
type openPath struct {
	suffix  string
	pattern *regexp.Regexp
	handler http.HandlerFunc
}

type openPaths map[string][]openPath

func (paths openPaths) add(op openOperation, handler http.HandlerFunc) bool {
	for _, id := range []string{"provider", "plugin_id"} {
		prefix, suffix, ok := strings.Cut(op.Path, "{"+id+"}")
		if !ok {
			continue
		}
		key := op.Method + " " + prefix + "{tail...}"
		expr := "^(?P<" + id + ">[^/].*?)"
		if id == "provider" {
			// Only short names and publisher/plugin/provider IDs can identify
			// providers. A bare detail route must not absorb management suffixes.
			expr = "^(?P<provider>[^/]+|[^/]+/[^/]+/[^/]+)"
		}
		// These operations have at most one trailing resource ID and an
		// optional literal action such as :activate.
		if before, rest, ok := strings.Cut(suffix, "{"); ok {
			resource, action, _ := strings.Cut(rest, "}")
			expr += regexp.QuoteMeta(before) + "(?P<" + resource + ">[^/]+)" + regexp.QuoteMeta(action)
		} else {
			expr += regexp.QuoteMeta(suffix)
		}
		paths[key] = append(paths[key], openPath{suffix, regexp.MustCompile(expr + "$"), handler})
		return true
	}
	return false
}

func (paths openPaths) register(mux *http.ServeMux) {
	for pattern, options := range paths {
		// Match /models/credentials before /credentials and the bare ID last.
		slices.SortFunc(options, func(a, b openPath) int { return len(b.suffix) - len(a.suffix) })
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			for _, route := range options {
				match := route.pattern.FindStringSubmatch(r.PathValue("tail"))
				if match == nil {
					continue
				}
				for i, name := range route.pattern.SubexpNames() {
					if i > 0 {
						r.SetPathValue(name, match[i])
					}
				}
				route.handler(w, r)
				return
			}
			http.NotFound(w, r)
		})
	}
}
