package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type Bootstrap struct {
	Tenant                    string
	System, Inputs            map[string]any
	Aliases                   []string
	InputOrder                []string
	Environment, Conversation string
	MaxVariableSize           int
}
type DecryptSecret func(ctx context.Context, tenant, ciphertext string) (string, error)

var ErrVariables = errors.New("invalid workflow variables")

// NewRunPool reads stored definitions without trusting their selector fields.
// Validate the complete document before decrypting any secret with its owning
// tenant's key. Plaintext is never stored on the reusable plan.
func NewRunPool(ctx context.Context, plan *engine.Plan, b Bootstrap, decrypt DecryptSecret) (*engine.Pool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if plan == nil || plan.RootID() == "" {
		return nil, ErrVariables
	}
	limit := b.MaxVariableSize
	if limit <= 0 {
		limit = 200 * 1024
	}
	var pending []engine.Write
	for _, group := range []struct{ prefix, stored string }{{"env", b.Environment}, {"conversation", b.Conversation}} {
		if group.prefix == "env" && b.Tenant == "" {
			continue
		}
		vars, err := app.ParseVariables(group.stored)
		if err != nil {
			return nil, ErrVariables
		}
		seen := map[string]bool{}
		for _, v := range vars {
			if seen[v.Name] || v.Normalize(group.prefix) != nil {
				return nil, ErrVariables
			}
			seen[v.Name] = true
			kind := engine.Kind(v.Type)
			if v.Type == "llm" {
				model := v.Value.(map[string]any)
				for _, key := range []string{"name", "provider"} {
					model[key] = strings.TrimSpace(model[key].(string))
				}
				if model["completion_params"] == nil {
					delete(model, "completion_params")
				}
				kind = engine.Object
			}
			if raw, err := json.Marshal(v.Value); err != nil || len(raw) > limit {
				return nil, ErrVariables
			}
			value, err := engine.Typed(kind, v.Value)
			if err != nil {
				return nil, ErrVariables
			}
			pending = append(pending, engine.Write{ID: v.ID, Name: v.Name, Description: v.Description, Selector: v.Selector, Value: value})
		}
	}
	sys := map[string]any{"files": []any{}}
	for k, v := range b.System {
		if v == nil {
			continue
		}
		if k == "workflow_execution_id" {
			if _, hasRun := b.System["workflow_run_id"]; hasRun {
				continue
			}
			k = "workflow_run_id"
		}
		sys[k] = v
	}
	add := func(prefix string, values map[string]any, order []string) error {
		added := map[string]bool{}
		for _, key := range append(slices.Clone(order), slices.Sorted(maps.Keys(values))...) {
			if _, present := values[key]; !present || added[key] {
				continue
			}
			added[key] = true
			v, err := engine.NewValue(values[key])
			if err != nil {
				return err
			}
			pending = append(pending, engine.Write{Selector: engine.Selector{prefix, key}, Value: v})
		}
		return nil
	}
	definitions := pending
	pending = nil
	if err := add("sys", sys, []string{"user_id", "app_id", "workflow_id", "files", "query", "conversation_id", "dialogue_count", "workflow_run_id"}); err != nil {
		return nil, err
	}
	pending = append(pending, definitions...)
	seen := map[string]bool{}
	for _, id := range append([]string{plan.RootID()}, b.Aliases...) {
		if id == "" || id == "sys" || id == "env" || id == "conversation" {
			return nil, ErrVariables
		}
		if !seen[id] {
			if err := add(id, b.Inputs, b.InputOrder); err != nil {
				return nil, err
			}
			seen[id] = true
		}
	}
	for i, w := range pending {
		if w.Value.Kind() != engine.Secret || w.Selector[0] != "env" {
			continue
		}
		if decrypt == nil {
			return nil, ErrVariables
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clear, err := decrypt(ctx, b.Tenant, w.Value.Text())
		if err != nil {
			return nil, err
		}
		pending[i].Value, err = engine.Typed(engine.Secret, clear)
		if err != nil {
			return nil, err
		}
	}
	p := engine.NewPool(plan.Namespaces()...)
	if _, err := p.Apply(pending...); err != nil {
		return nil, err
	}
	return p, nil
}
