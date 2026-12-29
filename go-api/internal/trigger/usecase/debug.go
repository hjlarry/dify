package usecase

import (
	"context"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type DebugStore interface {
	PollPlugin(context.Context, run.Principal, string, string, string, string) (string, error)
	PollWebhook(context.Context, run.Principal, string) (domain.Fields, error)
	PollSchedule(context.Context, run.Principal, string, domain.Schedule, time.Time) (bool, error)
}

type Debugger struct {
	Plugins Plugins
	Store   DebugStore
}

func (d Debugger) PollTrigger(ctx context.Context, p run.Principal, graph string, ids []string, single bool) (string, domain.Fields, error) {
	if p.Role != "account" || !p.Valid() {
		return "", nil, domain.ErrUnavailable
	}
	nodes, err := domain.Nodes(graph)
	if err != nil {
		return "", nil, err
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		node, ok := nodes[id]
		if !ok {
			return "", nil, identity.Reject(404, "not_found", "Node not found")
		}
		var inputs domain.Fields
		switch node.Kind() {
		case domain.WebhookTrigger:
			inputs, err = d.Store.PollWebhook(ctx, p, id)
		case domain.PluginTrigger:
			binding, parseErr := domain.ParseBinding(node.Data)
			if parseErr != nil {
				return "", nil, identity.Reject(400, "invalid_param", "Invalid plugin subscription")
			}
			var request string
			request, err = d.Store.PollPlugin(ctx, p, id, binding.Provider, binding.Subscription, binding.Event)
			if err == nil && request != "" {
				inputs, err = d.pluginEvent(ctx, p.Tenant, request, binding)
				if err != nil {
					return "", nil, identity.Reject(400, "invalid_param", "Plugin trigger invocation failed.")
				}
			}
		case domain.ScheduleTrigger:
			if single {
				return id, domain.Fields{}, nil
			}
			plan, parseErr := domain.ScheduleData(node.Data)
			if parseErr != nil {
				return "", nil, identity.Reject(400, "invalid_param", "Invalid schedule")
			}
			var due bool
			due, err = d.Store.PollSchedule(ctx, p, id, plan, time.Now().UTC())
			if due {
				inputs = domain.Fields{}
			}
		default:
			return "", nil, identity.Reject(400, "invalid_param", "Expected a trigger node")
		}
		if err != nil {
			return "", nil, err
		}
		if inputs != nil {
			return id, inputs, nil
		}
	}
	return "", nil, nil
}
