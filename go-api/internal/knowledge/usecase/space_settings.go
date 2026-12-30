package usecase

import (
	"context"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// A draft can receive both settings at once. Once a profile is active,
// replace just one profile against the revision belonging to that profile.
func settingChange(current, body domain.Object) (string, domain.Object, error) {
	active, _ := current["active_profile_revisions"].(domain.Object)
	if active == nil {
		return "", nil, domain.ErrRetrieval
	}
	if active["embedding"] == nil && active["retrieval"] == nil {
		return "updateSettings", body, nil
	}
	if fmt.Sprint(current["revision"]) != fmt.Sprint(body["expectedRevision"]) {
		failure := domain.PublicProductFailure(domain.Object{
			"action": "retry", "category": "conflict", "code": "KNOWLEDGE_SPACE_SETTINGS_REVISION_CONFLICT", "message": "Knowledge space settings have changed.", "retryPolicy": "manual",
		})
		return "", nil, &domain.ProductFailure{Status: 409, Details: failure}
	}
	model, _ := body["embedding"].(domain.Object)
	profile, _ := body["retrieval"].(domain.Object)
	if (model == nil) == (profile == nil) {
		return "", nil, domain.SpaceRejection(422)
	}
	if model != nil {
		return "updateEmbeddingProfile", model, nil
	}
	if active["retrieval"] == nil {
		return "", nil, domain.ErrProductOperation
	}
	return "updateRetrievalProfile", domain.Object{"expectedRevision": active["retrieval"], "profile": profile}, nil
}
func (s *Service) UpdateSpaceSettings(ctx context.Context, t ProductTarget, raw domain.Object) (domain.Object, error) {
	body, err := productPayload("SettingsPayload", raw)
	if err != nil {
		return nil, productValidation("SettingsPayload", raw)
	}
	if s.ProductJSON == nil {
		return nil, domain.ErrProductOperation
	}
	g, err := s.productGrant(ctx, t, "getSettings", "")
	if err != nil {
		return nil, err
	}
	t.remote = g.Space
	current, err := s.readProduct(ctx, g, domain.ProductCall{}, "SettingsResponse")
	if err != nil {
		return nil, err
	}
	operation, payload, err := settingChange(current, body)
	if err != nil {
		return nil, err
	}
	grant, err := s.productGrant(ctx, t, operation, "")
	if err != nil {
		return nil, err
	}
	call := domain.ProductCall{Payload: payload}
	if operation == "updateSettings" {
		settings, err := s.readProduct(ctx, grant, call, "SettingsResponse")
		if err != nil {
			return nil, err
		}
		return domain.Object{"settings": settings, "migration": nil}, nil
	}
	value, err := s.ProductJSON(ctx, grant, call)
	if err != nil {
		return nil, err
	}
	reply, ok := value.(domain.Object)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	_, snake := reply["run_state"]
	_, camel := reply["runState"]
	if snake || camel {
		migration, err := productResponse("KnowledgeFSProfileMigrationResponse", reply)
		if err != nil || migration["knowledge_space_id"] != g.Space {
			return nil, domain.ErrRetrieval
		}
		return domain.Object{"settings": current, "migration": migration}, nil
	}
	// An immediate application returns only the changed profile. Validate it
	// before requesting a fresh view of settings under a new read grant.
	model := "KnowledgeFSEmbeddingSettingsResponse"
	if operation == "updateRetrievalProfile" {
		model = "KnowledgeFSRetrievalSettingsResponse"
	}
	if _, err := productResponse(model, reply); err != nil {
		return nil, err
	}
	settings, err := s.ReadProduct(ctx, t, "getSettings", "", domain.ProductCall{}, "SettingsResponse")
	if err != nil {
		return nil, err
	}
	return domain.Object{"settings": settings, "migration": nil}, nil
}
