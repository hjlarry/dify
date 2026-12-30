package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// ProductTarget is derived from Console or dataset-key authentication. A
// request body cannot supply a remote space, principal or permission list.
type ProductTarget struct {
	domain.SpacePrincipal
	Control    string
	remote     string
	renewTrace string
}

func (s *Service) ServiceProduct(ctx context.Context, token, control string) (ProductTarget, error) {
	var target ProductTarget
	caller, err := s.Store.ProductCredential(ctx, token)
	if err != nil {
		return target, err
	}
	if err = s.CheckKnowledgeRate(ctx, caller.Tenant); err != nil {
		return target, err
	}
	remote, err := s.Store.ProductSpace(ctx, caller, control)
	if err != nil {
		return target, err
	}
	return ProductTarget{SpacePrincipal: domain.SpacePrincipal{Caller: caller, Channel: "service"}, Control: control, remote: remote}, nil
}

func ConsoleProduct(tenant, account, control string) ProductTarget {
	return ProductTarget{SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: tenant, User: account, Role: "account"}, Channel: "interactive"}, Control: control}
}

func (s *Service) productGrant(ctx context.Context, target ProductTarget, operation, resource string) (domain.SpaceGrant, error) {
	var empty domain.SpaceGrant
	a := domain.SpaceAccess{SpacePrincipal: target.SpacePrincipal, Product: true, RenewTrace: target.renewTrace, Control: target.Control, Operation: operation, Resource: resource}
	if _, err := a.Policy(); err != nil {
		return empty, domain.ErrProductRequest
	}
	if err := s.SpaceGate.Require(ctx, a.Tenant); err != nil {
		return empty, err
	}
	if a.Channel == "interactive" && !strings.HasPrefix(a.Control, "namespace:") {
		subject, err := s.SpaceSubject(ctx, a.Tenant, a.User, a.Control)
		if err != nil {
			return empty, err
		}
		a.Permissions = subject.Permissions
	}
	g, err := s.Spaces.grant(ctx, a)
	switch {
	case errors.Is(err, domain.ErrSpaceDisabled):
		return empty, domain.ErrProductOperation
	case errors.Is(err, domain.ErrSpaceDenied):
		return empty, domain.ErrProductAccess
	}
	if err == nil && target.remote != "" && g.Space != target.remote {
		return empty, domain.ErrProductAccess
	}
	return g, err
}

func (s *Service) spaceJSON(ctx context.Context, t ProductTarget, operation, resource string, call domain.ProductCall, model string) (domain.Object, error) {
	if s.ProductJSON == nil {
		return nil, domain.ErrProductOperation
	}
	g, err := s.productGrant(ctx, t, operation, resource)
	if err != nil {
		return nil, err
	}
	return s.readProduct(ctx, g, call, model)
}

func (s *Service) readProduct(ctx context.Context, g domain.SpaceGrant, call domain.ProductCall, model string) (domain.Object, error) {
	value, err := s.ProductJSON(ctx, g, call)
	if err != nil {
		return nil, err
	}
	if model == "" && value == nil {
		return nil, nil
	}
	row, ok := value.(domain.Object)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	if model == "GoldenQuestionEvidenceMatchResponse" {
		row, err = evidenceMatchReply(call, row)
		if err != nil {
			return nil, err
		}
	}
	result, err := productResponse("KnowledgeFS"+model, row)
	if err != nil {
		return nil, err
	}
	if id, ok := result["knowledge_space_id"].(string); ok && id != g.Space {
		return nil, domain.ErrRetrieval
	}
	for _, field := range []string{"data", "items"} {
		rows, _ := result[field].([]any)
		for _, v := range rows {
			item, _ := v.(domain.Object)
			if id, ok := item["knowledge_space_id"].(string); ok && id != g.Space {
				return nil, domain.ErrRetrieval
			}
		}
	}
	switch model {
	case "ProfileMigrationResponse":
		if result["id"] != call.Path["migrationId"] {
			return nil, domain.ErrRetrieval
		}
	case "ResearchTaskPartialListResponse":
		for _, v := range productItems(result) {
			row, _ := v.(domain.Object)
			if row["research_task_job_id"] != g.Resource {
				return nil, domain.ErrRetrieval
			}
		}
	case "TraceListResponse", "AnswerTraceResponse", "ResearchTaskListResponse", "ResearchTaskResponse":
		if g.Resource != "" && result["id"] != g.Resource {
			return nil, domain.ErrRetrieval
		}
		if err := s.showQueryImages(ctx, g, result); err != nil {
			return nil, err
		}
	case "DurableDeletionAcceptedResponse", "BulkDeletionAcceptedResponse":
		if !validDeletionJobs(result, g.Space) {
			return nil, domain.ErrRetrieval
		}
	case "DurableDeletionJobResponse":
		if result["id"] != g.Resource {
			return nil, domain.ErrRetrieval
		}
	}
	return result, nil
}

// The grant scopes the outer request. Validate the engine's nested jobs
// before exposing any of their status links or metadata.
func validDeletionJobs(result domain.Object, space string) bool {
	valid := func(item domain.Object) bool {
		job, _ := item["job"].(domain.Object)
		return job == nil || job["knowledge_space_id"] == space && domain.ValidProductResource(productText(job, "id"))
	}
	if !valid(result) {
		return false
	}
	if batch := productText(result, "batch_id"); batch != "" && !domain.ValidProductResource(batch) {
		return false
	}
	for _, key := range []string{"items", "results"} {
		rows, _ := result[key].([]any)
		for _, v := range rows {
			item, _ := v.(domain.Object)
			if !valid(item) {
				return false
			}
		}
	}
	return true
}

func productItems(row domain.Object) []any             { items, _ := row["data"].([]any); return items }
func productText(row domain.Object, key string) string { v, _ := row[key].(string); return v }

// Validate Console/API spellings, then use the operation's serialization
// aliases. Null entries in free-form dictionaries belong to their provider.
func productPayload(model string, raw domain.Object) (domain.Object, error) {
	name := "KnowledgeFS" + model
	body, err := productResponse(name, raw)
	if err != nil {
		return nil, domain.ErrProductRequest
	}
	return serializeModel(productModels[name], body).(domain.Object), nil
}

// ReadProduct accepts only named read operations. SQL scope and the
// capability, never a query parameter, supply the KnowledgeFS space.
func (s *Service) ReadProduct(ctx context.Context, target ProductTarget, operation, resource string, call domain.ProductCall, reply string) (domain.Object, error) {
	op, ok := domain.ProductSpec(operation)
	if !ok || op.Method != "GET" || op.Transport != "json" || call.Payload != nil {
		return nil, domain.ErrProductRequest
	}
	return s.spaceJSON(ctx, target, operation, resource, call, reply)
}
