package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type policyStage uint8

const (
	publishPolicy policyStage = iota
	runtimePolicy
)

func (s *Service) checkCredential(ctx context.Context, id, provider string, kind commercial.CredentialType, stage policyStage) error {
	if stage == runtimePolicy && s.Auth.Config.DisableRuntimeCredentialCheck {
		return nil
	}
	if s.Auth.Config.Edition != "ENTERPRISE" || id == "" {
		return nil
	}
	if s.Auth.Enterprise == nil {
		return commercial.ErrCredentialCheck
	}
	return s.Auth.Enterprise.CheckCredentialPolicy(ctx, id, provider, kind)
}

// CheckModel resolves credentials using the same selection as execution and
// verifies catalog membership. It never starts an inference or returns a key.
func (s *Service) CheckModel(ctx context.Context, scope domain.Scope, target domain.Target) error {
	w, err := s.workspace(ctx, scope, target)
	if err != nil {
		return err
	}
	p, err := w.Provider(target)
	if err != nil {
		return err
	}
	if !w.hasModel(p, target) {
		return domain.ErrMissing
	}
	_, err = s.resolve(ctx, w, target, publishPolicy)
	return err
}

// CheckToolPolicy applies only to workspace credentials. A provider can
// operate without a default key. An explicit selection cannot silently fall
// back to a different credential or to anonymous execution.
func (s *Service) CheckToolPolicy(ctx context.Context, scope domain.Scope, provider, credential string) error {
	if s.Auth.Config.Edition != "ENTERPRISE" || provider == "" {
		return nil
	}
	id, err := domain.ToolID(provider)
	if err != nil {
		if credential == "" {
			return nil
		}
		return domain.ErrCredentialMissing
	}
	rows, err := s.Store.ToolCredentials(ctx, scope, id, credential)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		if credential == "" {
			return nil
		}
		return domain.ErrCredentialMissing
	}
	if credential != "" && rows[0].ID != credential {
		return domain.ErrCredentialMissing
	}
	return s.checkCredential(ctx, rows[0].ID, provider, commercial.ToolCredential, publishPolicy)
}
