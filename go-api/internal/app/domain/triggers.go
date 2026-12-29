package domain

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	trigger "github.com/langgenius/dify/go-api/internal/trigger/domain"
)

type TriggerBinding struct {
	Node, Kind, Title, ProviderName string
	Provider, Event, Subscription   string
	Schedule                        *trigger.Schedule
}

// TriggerBindings keeps partial draft schedules and unbound plugin nodes
// editable. Only webhooks need a URL before publication.
func (g Graph) TriggerBindings(publish bool) ([]TriggerBinding, error) {
	var result []TriggerBinding
	var hooks, plugins int
	scheduled := false
	seen := map[string]bool{}
	for _, node := range g.roots {
		data := g.nodes[node]
		kind := text(data["type"])
		if kind == "start" || !publish && kind != "trigger-webhook" {
			continue
		}
		if node == "" || utf8.RuneCountInString(node) > 64 || seen[node] {
			return nil, Invalid("Invalid or duplicate trigger node id.")
		}
		seen[node] = true
		item := TriggerBinding{Node: node, Kind: kind, Title: text(data["title"]), ProviderName: text(data["provider_name"])}
		switch kind {
		case "trigger-webhook":
			hooks++
			if hooks > 5 {
				return nil, Invalid("Workflow exceeds maximum webhook trigger node limit.")
			}
		case "trigger-plugin":
			item.Subscription = text(data["subscription_id"])
			if item.Subscription != "" {
				plugins++
				if plugins > 5 {
					return nil, Invalid("Workflow exceeds maximum plugin trigger node limit.")
				}
				item.Provider, item.Event = text(data["provider_id"]), text(data["event_name"])
			}
		case "trigger-schedule":
			// Dify stores one plan, from the first schedule in graph order.
			if !scheduled {
				raw, err := json.Marshal(data)
				if err != nil {
					return nil, err
				}
				schedule, err := trigger.ScheduleData(raw)
				if err != nil {
					return nil, Invalid(err.Error())
				}
				item.Schedule = &schedule
				scheduled = true
			}
		default:
			return nil, Invalid("Invalid trigger node type.")
		}
		result = append(result, item)
	}
	return result, nil
}

var (
	ErrTriggerApp = identity.Reject(404, "app_not_found", "App not found.")
	ErrTrigger    = identity.Reject(404, "app_trigger_not_found", "Trigger not found.")
	ErrWebhook    = identity.Reject(404, "webhook_trigger_not_found", "Webhook trigger not found for this node.")
)

type Triggers interface {
	Webhook(context.Context, Scope, string) (WebhookInfo, error)
	Triggers(context.Context, Scope) ([]TriggerInfo, error)
	EnableTrigger(context.Context, Scope, string, bool) (TriggerInfo, error)
}

type WebhookInfo struct {
	ID      string `json:"id"`
	Node    string `json:"node_id"`
	Webhook string `json:"webhook_id"`
	Public  string `json:"webhook_url"`
	Debug   string `json:"webhook_debug_url"`
	Created string `json:"created_at"`
}

type TriggerInfo struct {
	ID       string `json:"id"`
	Kind     string `json:"trigger_type"`
	Title    string `json:"title"`
	Node     string `json:"node_id"`
	Provider string `json:"provider_name"`
	Icon     string `json:"icon"`
	Status   string `json:"status"`
	Created  string `json:"created_at"`
	Updated  string `json:"updated_at"`
}
