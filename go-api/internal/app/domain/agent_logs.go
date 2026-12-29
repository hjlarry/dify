package domain

import (
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Sources preserve the order of the Console filters. A conversation that
// matches several scopes is represented by its last matching scope.
type LogQuery struct {
	Page, Limit                        int
	Keyword, Start, End                string
	Created, Ascending                 bool
	Sources, Statuses, Users, Accounts []string
}

type LogSelection struct {
	Visible map[string]LogIdentity
	LogQuery
	Dates           StatisticRange
	Scopes, Callers []string
}

func (q LogQuery) Select(app string, dates StatisticRange, callers map[string]string) (LogSelection, error) {
	f := LogSelection{LogQuery: q, Dates: dates}
	f.Statuses = nil
	for _, item := range q.Statuses {
		v := strings.ToLower(strings.TrimSpace(item))
		switch v {
		case "success", "normal":
			v = "success"
		case "error", "failed":
			v = "failed"
		case "paused":
		default:
			return f, identity.Reject(400, "bad_request", "Unsupported status: "+item)
		}
		if !slices.Contains(f.Statuses, v) {
			f.Statuses = append(f.Statuses, v)
		}
	}
	if len(q.Sources) == 0 {
		f.Scopes = []string{"webapp", "workflow"}
		return f, nil
	}
	broad := false
	for _, raw := range q.Sources {
		s, err := ParseLogSource(raw)
		if err != nil {
			return f, err
		}
		switch {
		case s.Kind == "all":
			f.Scopes = []string{"webapp", "workflow"}
			return f, nil
		case s.Kind == "workflow":
			scope := "workflow"
			if s.App != "" {
				scope += ":" + s.App
			}
			if s.Workflow != "" {
				scope += ":" + s.Workflow + ":" + s.Version + ":" + s.Node
			}
			f.Scopes = append(f.Scopes, scope)
		case s.Caller != "":
			if id := callers[s.Caller]; id != "" {
				f.Callers = append(f.Callers, id)
			}
		case s.App != "" && s.App != app:
			continue
		case s.Direct:
			f.Scopes = append(f.Scopes, "direct")
		case s.Invoke != "":
			f.Scopes = append(f.Scopes, s.Invoke)
		default:
			broad = true
			f.Scopes = append(f.Scopes, "webapp")
		}
	}
	if broad {
		f.Scopes = slices.DeleteFunc(f.Scopes, func(s string) bool {
			return !(s == "webapp" || s == "direct" || s == "debugger" || s == "workflow" || strings.HasPrefix(s, "workflow:"))
		})
	} else if len(f.Callers) > 0 {
		f.Scopes = append(f.Scopes, "caller")
	}
	// The last matching scope takes precedence, even for repeated query keys.
	seen := map[string]bool{}
	slices.Reverse(f.Scopes)
	f.Scopes = slices.DeleteFunc(f.Scopes, func(s string) bool { exists := seen[s]; seen[s] = true; return exists })
	slices.Reverse(f.Scopes)
	return f, nil
}
