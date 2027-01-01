package usecase

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) VerifyExternal(ctx context.Context, sc domain.Scope, in domain.ExternalVerify) (domain.ExternalProof, error) {
	var proof domain.ExternalProof
	cfg := s.Auth.Config.ExternalAgents
	if !cfg.Enabled || s.ExternalGateway == nil {
		return proof, domain.ErrExternalDisabled
	}
	if err := in.Validate(); err != nil {
		return proof, err
	}
	sc.Agent = in.Agent
	if _, err := s.ExternalAccess(ctx, sc, true, false); err != nil {
		return proof, err
	}
	var previous domain.Connection
	var err error
	if in.Agent != "" {
		_, previous, err = s.Apps.ExternalDetail(ctx, sc)
		if err != nil {
			return proof, err
		}
		if previous.ID != in.Expected {
			return proof, domain.ErrExternalConflict
		}
	}
	var credential domain.ExternalCredential
	if in.Auth == "bearer" {
		if in.Action == "keep" {
			before, err := url.Parse(previous.Endpoint)
			if err != nil {
				return proof, domain.ErrExternalInput
			}
			after, err := url.Parse(in.Endpoint)
			if err != nil || previous.AuthType != "bearer" || !strings.EqualFold(before.Host, after.Host) {
				return proof, domain.ErrExternalInput
			}
		}
		credential, err = s.Apps.ExternalSecret(ctx, sc, in.Expected, in.Credential, in.Action == "keep")
		if err != nil {
			return proof, err
		}
	}
	in.Credential = ""
	deadline, cancel := context.WithTimeout(ctx, time.Duration(cfg.Limits.Timeout)*time.Second)
	defer cancel()
	proof, err = s.ExternalGateway.Verify(deadline, in, credential.Plain)
	if err != nil {
		return proof, err
	}
	var secret any
	if credential.Sealed != "" {
		secret = credential.Sealed
	}
	proof.Fingerprint, err = domain.ExternalFingerprint(map[string]any{
		"endpoint": in.Endpoint, "interface": proof.Interface, "auth_type": in.Auth, "credential": secret,
		"card": proof.Fingerprint, "profile": domain.ExternalProfile,
	}, false)
	if err != nil {
		return proof, err
	}
	proof.Warnings = domain.ConnectionWarnings(previous.Card, proof.Card)
	proof.ID = uuid.NewString()
	proof.Created = time.Now().UTC().Truncate(time.Microsecond)
	proof.Expires = proof.Created.Add(time.Duration(cfg.Limits.Verification) * time.Second)
	proof.Endpoint, proof.Expected, proof.Auth, proof.Sealed = in.Endpoint, in.Expected, in.Auth, credential.Sealed
	return proof, s.Apps.SaveExternalVerification(ctx, sc, proof)
}

func (s *Service) SaveExternal(ctx context.Context, sc domain.Scope, v domain.ExternalSave) (domain.View, error) {
	if sc.Agent == "" && !s.Auth.Config.ExternalAgents.Enabled {
		return nil, domain.ErrExternalDisabled
	}
	if _, err := s.ExternalAccess(ctx, sc, true, false); err != nil {
		return nil, err
	}
	if err := v.Validate(sc.Agent); err != nil {
		return nil, err
	}
	return s.Apps.CommitExternal(ctx, sc, v)
}

func (s *Service) ChangeExternal(ctx context.Context, sc domain.Scope, c domain.ExternalChange) (domain.View, error) {
	a, err := s.ExternalAccess(ctx, sc, true, false)
	if err != nil {
		return nil, err
	}
	if c.Kind == "info" {
		if c.Revision < 1 || c.Changes == nil {
			return nil, domain.ErrExternalInput
		}
		if err = domain.ValidateExternalMetadata(c.Changes); err != nil {
			return nil, err
		}
	}
	if err = s.Apps.ChangeExternal(ctx, sc, c); err != nil || c.Kind == "delete" {
		return nil, err
	}
	item, _, err := s.Apps.ExternalDetail(ctx, sc)
	if err == nil {
		a.present(item)
	}
	return item, err
}
