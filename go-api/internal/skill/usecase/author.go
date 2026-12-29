package usecase

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

//go:embed authoring.txt
var authoring string

type DraftStore interface {
	AttachmentStore
	Draft(context.Context, domain.Scope, string) (domain.Draft, error)
	ApplyPlan(context.Context, domain.Scope, domain.Draft, []domain.Change) (domain.Draft, error)
}

type Resolver interface {
	Resolve(context.Context, provider.Scope, provider.Target) (provider.Model, error)
}
type Client interface {
	provider.LanguageModel
	Schema(context.Context, provider.Model) (provider.Object, error)
}

type Author struct {
	Store  DraftStore
	Models Resolver
	Client Client
}

type Event = map[string]any
type emit func(string, Event) error

func (a Author) request(ctx context.Context, sc domain.Scope, d domain.Draft, in domain.Assist) (provider.LLMRequest, error) {
	var req provider.LLMRequest
	target := provider.Target{Type: "llm"}
	settings := provider.Object{"temperature": 0.7}
	missing := domain.Fail("default_model_not_configured", "the workspace has no default reasoning model configured")
	if in.Model != nil {
		missing = domain.Fail("skill_assistant_model_unavailable", "Model provider is unavailable.")
		id, err := provider.ParseID(in.Model.Provider)
		if err != nil {
			return req, missing
		}
		target.Provider, target.Model = id, in.Model.Model
		maps.Copy(settings, in.Model.Settings)
	}
	if a.Models == nil || a.Client == nil {
		return req, missing
	}
	m, err := a.Models.Resolve(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, target)
	if err != nil || m.Tenant != sc.Tenant || m.Name == "" || m.Type != "llm" || in.Model != nil && (m.ID != target.Provider || m.Name != target.Model) {
		return req, missing
	}
	m.CreatedBy = "skill_builder"
	vision := false
	if len(in.Attachments) > 0 {
		if schema, err := a.Client.Schema(ctx, m); err == nil {
			features, _ := schema["features"].([]any)
			for _, feature := range features {
				if feature == "vision" {
					vision = true
					break
				}
			}
		}
	}
	text, images, err := attachments(ctx, a.Store, sc, in.Attachments, vision)
	if err != nil {
		return req, err
	}
	prompt := in.Prompt(d, text)
	var content any = prompt
	if len(images) > 0 {
		content = append([]provider.Object{{"type": "text", "data": prompt}}, images...)
	}
	return provider.LLMRequest{Model: m, Parameters: settings, Messages: []provider.Object{{"role": "system", "content": authoring}, {"role": "user", "content": content}}, Stream: true}, nil
}

var tagged = regexp.MustCompile(`(?is)<think(?:\s[^<>]{0,512})?>(.*?)</think>`)

func (a Author) generate(ctx context.Context, req provider.LLMRequest, send emit) (string, error) {
	var raw strings.Builder
	received := false
	emitPart := func(text string) error { return send("skill_assistant_reasoning_chunk", Event{"reasoning": text}) }
	run := func() error {
		return a.Client.InvokeLLM(ctx, req, func(chunk provider.Chunk) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			received = true
			for _, part := range chunk.ReasoningParts() {
				if err := emitPart(part); err != nil {
					return err
				}
			}
			text := chunk.Text()
			if len(text) > (4<<20)-raw.Len() {
				return provider.ErrProtocol
			}
			raw.WriteString(text)
			return nil
		})
	}
	err := run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// An unsupported stream or an empty completion can use a single blocking
	// retry. Never replay a failed partially delivered response.
	if !received || err == nil && strings.TrimSpace(raw.String()) == "" {
		req.Stream = false
		raw.Reset()
		err = run()
	}
	if err != nil {
		return "", &domain.Failure{Status: 422, Code: "skill_assistant_failed", Message: "the Skill Authoring assistant could not generate a response"}
	}
	text := raw.String()
	for _, m := range tagged.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			if err := emitPart(m[1]); err != nil {
				return "", err
			}
		}
	}
	return tagged.ReplaceAllString(text, ""), nil
}

const followUp = `Generate 2-3 concise clickable follow-up replies the user could send next.
They must be specific to the user's Skill Builder request and the assistant reply.
Do not include generic actions like continue, ok, or looks good.
Only suggest actions for the current Skill. Never suggest creating another Skill, starting a new Skill, or switching Skills.
Never suggest reviewing, confirming, or choosing a kebab-case name or display name.
Return exactly one JSON object and no markdown fences, prose, or explanation.
Required schema: {"suggestions": ["...", "..."]}

User request:
%s

Assistant reply:
%s`

func (a Author) suggestions(ctx context.Context, req provider.LLMRequest, message string, p domain.Plan) []string {
	for _, s := range p.Suggestions {
		if strings.TrimSpace(s) != "" {
			return domain.FilterSuggestions(p.Suggestions)
		}
	}
	req.Stream = false
	req.Messages = []provider.Object{{"role": "system", "content": "You generate concise suggested user replies for Dify Skill Builder."}, {"role": "user", "content": fmt.Sprintf(followUp, message, p.Reply)}}
	result, err := provider.Complete(ctx, a.Client, req, nil)
	if err != nil {
		return nil
	}
	return domain.ParseSuggestions(result.Text)
}

func (a Author) run(ctx context.Context, sc domain.Scope, id string, in domain.Assist, send emit) error {
	progress := func(stage string) error { return send("skill_assistant_progress", Event{"stage": stage}) }
	if err := progress("reading_draft"); err != nil {
		return err
	}
	if err := progress("generating_plan"); err != nil {
		return err
	}
	d, err := a.Store.Draft(ctx, sc, id)
	if err != nil {
		return err
	}
	req, err := a.request(ctx, sc, d, in)
	if err != nil {
		return err
	}
	raw, err := a.generate(ctx, req, send)
	if err != nil {
		return err
	}
	plan, err := in.Plan(d, raw)
	if err != nil {
		return err
	}
	suggestions := a.suggestions(ctx, req, in.Message, plan)
	if (plan.Name != nil && *plan.Name != "") || (plan.Display != nil && *plan.Display != "") {
		if err = send("skill_assistant_name_suggestion", Event{"name": plan.Name, "display_name": plan.Display}); err != nil {
			return err
		}
	}
	reply := strings.TrimSpace(plan.Reply)
	if reply == "" {
		reply = "Done."
	}
	if err = send("message", Event{"answer": reply}); err != nil {
		return err
	}
	if len(suggestions) > 0 {
		if err = send("skill_assistant_suggestions", Event{"suggestions": suggestions}); err != nil {
			return err
		}
	}
	if len(plan.Operations) > 0 {
		if err = progress("applying_changes"); err != nil {
			return err
		}
		updated, err := a.Store.ApplyPlan(ctx, sc, d, plan.Operations)
		if err != nil {
			return err
		}
		if err = progress("updating_editor"); err != nil {
			return err
		}
		ops := make([]Event, len(plan.Operations))
		for i, op := range plan.Operations {
			ops[i] = Event{"operation": op.Op, "path": op.Path}
		}
		if err = send("skill_detail_updated", Event{"detail": updated, "operations": ops}); err != nil {
			return err
		}
	}
	return send("message_end", Event{})
}

// After SSE headers have been flushed all failures are terminal stream
// events. A disconnected client must not trigger another write or draft edit.
func (a Author) Stream(ctx context.Context, sc domain.Scope, id string, in domain.Assist, write func(any) error) error {
	mid := uuid.NewString()
	var writeErr error
	send := func(event string, out Event) error {
		if writeErr != nil {
			return writeErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		out["id"], out["event"] = mid, event
		writeErr = write(out)
		return writeErr
	}
	err := a.run(ctx, sc, id, in, send)
	if writeErr != nil {
		return writeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	var failure *domain.Failure
	if !errors.As(err, &failure) {
		failure = &domain.Failure{Code: "skill_assistant_failed", Status: 422, Message: "the Skill Authoring assistant could not apply its response"}
	}
	status := failure.Status
	if failure.Code == "skill_name_conflict" {
		status = 422
	}
	return send("error", Event{"code": failure.Code, "status": status, "message": failure.Message})
}
