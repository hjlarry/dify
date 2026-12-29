package domain

import (
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// LogSource identifies a retained Agent entry surface. Caller IDs are
// populated from the permission-filtered HMAC catalogue, never the request.
type LogSource struct {
	Kind, App, Workflow, Version, Node, Invoke, Caller string
	Direct                                             bool
	Callers                                            []string
}

func ParseLogSource(raw string) (LogSource, error) {
	name := strings.TrimSpace(raw)
	key := strings.ToLower(name)
	switch key {
	case "all":
		return LogSource{Kind: "all"}, nil
	case "webapp", "workflow":
		return LogSource{Kind: key}, nil
	case "":
		if raw == "" {
			return LogSource{Kind: "all"}, nil
		}
		return LogSource{Kind: "webapp"}, nil
	}
	parts := strings.Split(name, ":")
	if len(parts) > 1 {
		switch strings.ToLower(parts[0]) {
		case "caller":
			return LogSource{Kind: "webapp", Caller: name}, nil
		case "direct", "webapp":
			if len(parts) == 2 && parts[1] != "" {
				return LogSource{Kind: "webapp", App: parts[1], Direct: strings.EqualFold(parts[0], "direct")}, nil
			}
		case "workflow":
			if len(parts) == 2 && parts[1] != "" {
				return LogSource{Kind: "workflow", App: parts[1]}, nil
			}
			// Timestamped workflow versions themselves contain colons.
			if len(parts) >= 5 {
				for _, v := range parts[1:] {
					if v == "" {
						return LogSource{}, invalidLogSource(raw)
					}
				}
				return LogSource{Kind: "workflow", App: parts[1], Workflow: parts[2], Version: strings.Join(parts[3:len(parts)-1], ":"), Node: parts[len(parts)-1]}, nil
			}
		}
	}
	invoke := ""
	switch key {
	case "api", "service-api", "service_api":
		invoke = "service-api"
	case "console", "explore", "explore-app", "explore_app":
		invoke = "explore"
	case "web", "web-app", "web_app":
		invoke = "web-app"
	case "debugger", "dev":
		invoke = "debugger"
	case "openapi", "trigger":
		invoke = key
	default:
		return LogSource{}, invalidLogSource(raw)
	}
	return LogSource{Kind: "webapp", Invoke: invoke}, nil
}

func invalidLogSource(s string) error {
	return identity.Reject(400, "bad_request", "Unsupported source: "+s)
}
