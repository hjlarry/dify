package usecase

import (
	"context"
	"errors"
	"maps"
	"sync"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

const DefaultBuilderWorkers = 6

func (g Generator) buildNode(ctx context.Context, b generation.Builder, n provider.Object) (provider.Object, *generation.Issue) {
	stage := "Builder " + n["id"].(string)
	kind := n["node_type"].(string)
	system, user := b.Prompts(n)
	reply, err := g.stage(ctx, stage, maps.Clone(g.Parameters), stageMessages(system, user), func(value provider.Object) *generation.Issue {
		if issue := generation.ConfigIssue(stage, kind, value); issue != nil || kind != "template-transform" {
			return issue
		}
		template := value["config"].(provider.Object)["template"].(string)
		if g.Templates != nil {
			valid, err := g.Templates.ParseTemplate(ctx, template)
			if err == nil {
				if !valid {
					return generation.TemplateSyntaxIssue(stage)
				}
				return nil
			}
		}
		// An unavailable parser cannot be fixed with another paid model call.
		return &generation.Issue{Code: "MODEL_ERROR", Detail: "Failed to build workflow graph: Template validation unavailable."}
	})
	if err != nil {
		return nil, err
	}
	return reply.Data["config"].(provider.Object), nil
}

// Build only admits a validated plan. Kept nodes are copied during assembly.
// A failed builder cancels pending model calls and discards all partial data.
func (g Generator) Build(ctx context.Context, b generation.Builder) (map[string]provider.Object, *generation.Issue) {
	pending := make(chan provider.Object, len(b.Plan.Nodes))
	for _, n := range b.Plan.Nodes {
		if !b.Keep(n) {
			pending <- n
		}
	}
	close(pending)
	workers := g.BuilderWorkers
	if workers < 1 {
		workers = DefaultBuilderWorkers
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	configs := make(map[string]provider.Object, len(pending))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range min(workers, len(pending)) {
		wg.Go(func() {
			for n := range pending {
				if ctx.Err() != nil {
					return
				}
				config, issue := g.buildNode(ctx, b, n)
				if issue != nil {
					cancel(issue)
					return
				}
				mu.Lock()
				configs[n["id"].(string)] = config
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		var issue *generation.Issue
		if errors.As(err, &issue) {
			return nil, issue
		}
		return nil, &generation.Issue{Code: "MODEL_ERROR", Detail: "Failed to build workflow graph: Request canceled."}
	}
	return configs, nil
}
