package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type KeyInput struct {
	connection.Reference
	Name        string
	Credentials provider.Credentials `json:"-"`
}

func (s *Service) checkPersonalKey(ctx context.Context, g connection.Guest, tool provider.ToolProvider, values provider.Credentials) (provider.CredentialCheck, error) {
	check, err := s.Personal.Daemon.CheckTool(ctx, provider.Dispatch{Tenant: g.Tenant, User: g.User, ID: tool.ID, Identifier: tool.Identifier, Credentials: values, CredentialType: "api-key"})
	if err != nil {
		return provider.CredentialCheck{}, connection.ErrCheckUnavailable
	}
	return check, nil
}

func (s *Service) checkReplacement(ctx context.Context, g connection.Guest, target personalTarget, credentials provider.Credentials) (provider.Credentials, error) {
	values, err := connection.NormalizeKey(target.tool, credentials)
	if err != nil {
		return nil, err
	}
	check, err := s.checkPersonalKey(ctx, g, target.tool, values)
	if err != nil {
		return nil, err
	}
	switch check.Status {
	case "valid", "unsupported":
		return values, nil
	case "invalid":
		return nil, connection.ErrCredentials
	default:
		return nil, connection.ErrCheckUnavailable
	}
}

func (s *Service) acceptance(ctx context.Context, previous, current connection.Contract) (connection.Acceptance, error) {
	source, err := s.saveContract(ctx, previous)
	if err != nil {
		return connection.Acceptance{}, err
	}
	id, err := s.saveContract(ctx, current)
	if err != nil {
		return connection.Acceptance{}, err
	}
	if source == id {
		source = ""
	}
	return connection.Acceptance{Revision: id, Source: source}, nil
}

func (s *Service) CreatePersonalKey(ctx context.Context, g connection.Guest, in KeyInput) (connection.Summary, error) {
	var empty connection.Summary
	target, err := s.personalTarget(ctx, g, in.Reference, "api-key")
	if err != nil {
		return empty, err
	}
	values, err := s.checkReplacement(ctx, g, target, in.Credentials)
	if err != nil {
		return empty, err
	}
	// Do not keep database locks during a plugin call. Re-read both the
	// publication and provider authority before recording the approval.
	target, err = s.personalTarget(ctx, g, in.Reference, "api-key")
	if err != nil {
		return empty, err
	}
	sealed, err := s.sealConnection(ctx, g.Tenant, values)
	if err != nil {
		return empty, err
	}
	approval, err := s.acceptance(ctx, target.previous, target.current)
	if err != nil {
		return empty, err
	}
	return s.Apps.CreatePersonalKey(ctx, g, connection.NewKey{Workflow: target.workflow, Provider: target.requirement.Provider, Name: in.Name, Sealed: sealed, Approval: approval})
}

// Renaming remains available after a node or plugin is removed. A replacement
// approves only the provider, never other requirements in the same graph.
func (s *Service) EditPersonalConnection(ctx context.Context, g connection.Guest, id string, in KeyInput) (connection.Summary, error) {
	var empty connection.Summary
	old, err := s.Apps.PersonalConnection(ctx, g, id)
	if err != nil {
		return empty, err
	}
	change := connection.Change{Name: in.Name, Touch: true}
	if in.Credentials != nil {
		if old.Info.Kind != "api-key" {
			return empty, connection.ErrConfiguration
		}
		previous, err := s.Apps.LoadConnectionRevision(ctx, g.Tenant, g.App, in.Revision)
		if err != nil {
			return empty, err
		}
		target, err := s.requireProvider(ctx, previous, old.Info.Provider, "")
		if err != nil {
			return empty, err
		}
		values, err := s.checkReplacement(ctx, g, target, in.Credentials)
		if err != nil {
			return empty, err
		}
		target, err = s.requireProvider(ctx, previous, old.Info.Provider, "")
		if err != nil {
			return empty, err
		}
		change.Approval, err = s.acceptance(ctx, target.previous, target.current)
		if err != nil {
			return empty, err
		}
		change.Sealed, err = s.sealConnection(ctx, g.Tenant, values)
		if err != nil {
			return empty, err
		}
		change.State = "connected"
	}
	row, err := s.Apps.UpdatePersonalConnection(ctx, g, old.Guard(), change)
	return row.Info, err
}
