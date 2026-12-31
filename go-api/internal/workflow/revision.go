package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

type InstructionError string

func (e InstructionError) Error() string { return string(e) }

func (s *Service) GenerateInstruction(ctx context.Context, p domain.Principal, cfg EditorModel, node, language string, r generation.Revision) (provider.Object, error) {
	if node == "" && r.Current == "" {
		return nil, InstructionError("incompatible parameters")
	}
	if _, err := s.Runs.AppMode(ctx, p.Tenant, p.App); err != nil {
		if errors.Is(err, domain.ErrNoWorkflow) {
			return nil, InstructionError("app " + p.App + " not found")
		}
		return nil, err
	}
	sc := provider.Scope{Tenant: p.Tenant, Account: p.User}
	if node == "" {
		last, err := s.Runs.RevisionChat(ctx, p)
		if err != nil {
			return nil, err
		}
		return s.revise(ctx, sc, cfg, p.App, r, last)
	}
	draft, err := s.Runs.Definition(ctx, domain.Target{Principal: p, Draft: true})
	if errors.Is(err, domain.ErrNoWorkflow) {
		return nil, InstructionError("workflow " + p.App + " not found")
	}
	if err != nil {
		return nil, err
	}
	if generation.IsInitial(r.Current, language) {
		kind := generation.NodeKind(draft.Graph, node)
		switch kind {
		case "":
			return nil, InstructionError("node " + node + " not found")
		case "llm", "agent":
			return s.GenerateRule(ctx, sc, cfg, p.App, r.Instruction, true)
		case "code":
			return s.GenerateCode(ctx, sc, cfg, p.App, r.Instruction, language)
		default:
			return provider.Object{"error": "invalid node type: " + kind}, nil
		}
	}
	last, err := s.nodeContext(ctx, p, draft.ID, node)
	if err != nil {
		return nil, err
	}
	return s.revise(ctx, sc, cfg, p.App, r, last)
}

func (s *Service) nodeContext(ctx context.Context, p domain.Principal, draft, node string) (generation.PriorRun, error) {
	row, err := s.Runs.RevisionNode(ctx, p, draft, node)
	if errors.Is(err, domain.ErrNoRun) {
		return generation.PriorRun{}, nil
	}
	if err != nil {
		return generation.PriorRun{}, err
	}
	inputs := json.RawMessage(row.Inputs)
	if row.Offload != "" {
		inputs, err = s.debugFileBytes(ctx, p, row.Offload)
		if err != nil || !json.Valid(inputs) {
			if ctx.Err() != nil {
				return generation.PriorRun{}, ctx.Err()
			}
			return generation.PriorRun{}, InstructionError("Could not load inputs from the last run.")
		}
	}
	return generation.NodeContext(row.NodeType, row.Status, row.Error, inputs, row.Logs)
}

func (s *Service) revise(ctx context.Context, sc provider.Scope, cfg EditorModel, app string, r generation.Revision, last generation.PriorRun) (provider.Object, error) {
	system, user, err := r.Prompts(last)
	if err != nil {
		return nil, err
	}
	model, err := s.editorModel(ctx, sc, cfg, app, "instruction_modification")
	if err != nil {
		return nil, err
	}
	params, stop := generation.RevisionParameters(cfg.Parameters)
	start := time.Now()
	response, err := s.editorResult(ctx, provider.LLMRequest{Model: model, Parameters: params, Stop: stop}, system, user)
	text := response.Text
	if err != nil {
		s.recordGeneration(ctx, model, start, response, "instruction_modify", r.Instruction, "", editorFailure("generate"))
		return provider.Object{"error": editorFailure("generate")}, ctx.Err()
	}
	data, ok := generation.RevisionOutput(text)
	if !ok {
		s.recordGeneration(ctx, model, start, response, "instruction_modify", r.Instruction, "", "Invalid revision output")
		return provider.Object{"error": "Failed to generate. Error: Could not find a valid JSON object in response: " + text}, nil
	}
	encoded, _ := json.Marshal(data)
	s.recordGeneration(ctx, model, start, response, "instruction_modify", r.Instruction, string(encoded), "")
	return data, nil
}
