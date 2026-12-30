package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Read the selection and encrypted config in a single snapshot, and release
// the connection before opening the tenant vault or making a network call.
func (s *Store) TraceDestination(ctx context.Context, tenant, app string) (domain.TraceDestination, error) {
	rows, err := sqlc.New(s.Pool).TraceDestinations(ctx, sqlc.TraceDestinationsParams{Tenant: tenant, App: app})
	if err != nil || len(rows) == 0 {
		return domain.TraceDestination{}, err
	}
	policy := domain.ReadTracePolicy(rows[0].Policy)
	if policy.Enabled && policy.Provider != nil {
		for _, r := range rows {
			if r.Provider == *policy.Provider {
				return domain.TraceDestination{Provider: r.Provider, Config: string(r.Config), Updated: r.UpdatedAt.Time}, nil
			}
		}
	}
	return domain.TraceDestination{}, nil
}

func (s *Store) TracePolicy(ctx context.Context, sc domain.Scope) (domain.TracePolicy, error) {
	return tracePolicy(ctx, sqlc.New(s.Pool), sc)
}
func tracePolicy(ctx context.Context, q *sqlc.Queries, sc domain.Scope) (domain.TracePolicy, error) {
	raw, err := q.ConsoleTracePolicy(ctx, sqlc.ConsoleTracePolicyParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil {
		return domain.TracePolicy{}, missing(err, domain.ErrConsoleApp)
	}
	return domain.ReadTracePolicy(raw), nil
}

func (s *Store) TraceConfig(ctx context.Context, sc domain.Scope, name string) (*domain.TraceConfig, error) {
	if len(domain.TraceSecrets(name)) == 0 {
		return nil, domain.ErrTraceProvider
	}
	row, err := sqlc.New(s.Pool).ConsoleTraceConfig(ctx, sqlc.ConsoleTraceConfigParams{Tenant: sc.Tenant, App: sc.App, Provider: name})
	if err != nil {
		return nil, missing(err, domain.ErrConsoleApp)
	}
	if row.ID == "" {
		return nil, nil
	}
	return &domain.TraceConfig{
		ID: row.ID, App: sc.App, Provider: name, Encrypted: row.Config,
		Active: row.Active, Created: row.CreatedAt.Time, Updated: row.UpdatedAt.Time,
	}, nil
}

func (s *Store) withTraceApp(ctx context.Context, sc domain.Scope, fn func(q *sqlc.Queries) error) error {
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Status != "normal" {
			return domain.ErrConsoleApp
		}
		return fn(q)
	})
	if errors.Is(err, domain.ErrMissing) {
		return domain.ErrConsoleApp
	}
	return err
}

// Check the row identity, active flag and encrypted values verified earlier.
// Timestamp precision alone cannot detect two writes in the same second.
func lockTraceRevision(ctx context.Context, q *sqlc.Queries, sc domain.Scope, name string, prev *domain.TraceConfig) error {
	if prev == nil || prev.App != sc.App || prev.Provider != name {
		return domain.ErrTraceConflict
	}
	_, err := q.LockTraceRevision(ctx, sqlc.LockTraceRevisionParams{
		Tenant: sc.Tenant, App: sc.App, Provider: name, ID: prev.ID, Active: prev.Active, Config: prev.Encrypted,
	})
	return missing(err, domain.ErrTraceConflict)
}

func setTracePolicy(ctx context.Context, q *sqlc.Queries, sc domain.Scope, policy domain.TracePolicy) error {
	raw, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	n, err := q.SetTracePolicy(ctx, sqlc.SetTracePolicyParams{Tenant: sc.Tenant, App: sc.App, Policy: string(raw)})
	if err == nil && n != 1 {
		return domain.ErrConsoleApp
	}
	return err
}

func (s *Store) SaveTraceConfig(ctx context.Context, sc domain.Scope, name, encrypted string, prev *domain.TraceConfig, activate bool) error {
	if len(domain.TraceSecrets(name)) == 0 {
		return domain.ErrTraceProvider
	}
	return s.withTraceApp(ctx, sc, func(q *sqlc.Queries) error {
		if prev == nil {
			n, err := q.InsertTraceConfig(ctx, sqlc.InsertTraceConfigParams{Tenant: sc.Tenant, App: sc.App, Provider: name, Config: encrypted})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrTraceExists
			}
		} else {
			if err := lockTraceRevision(ctx, q, sc, name, prev); err != nil {
				return err
			}
			n, err := q.UpdateTraceConfig(ctx, sqlc.UpdateTraceConfigParams{Tenant: sc.Tenant, App: sc.App, Provider: name, Config: encrypted, ID: prev.ID, Activate: activate})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrTraceConflict
			}
		}
		if !activate {
			return nil
		}
		p, err := tracePolicy(ctx, q, sc)
		if err != nil {
			return err
		}
		p.Enabled, p.Provider = true, &name
		return setTracePolicy(ctx, q, sc, p)
	})
}

func (s *Store) SetTracePolicy(ctx context.Context, sc domain.Scope, p domain.TracePolicy, prev *domain.TraceConfig) error {
	if p.Provider != nil && len(domain.TraceSecrets(*p.Provider)) == 0 {
		return domain.ErrTraceProvider
	}
	return s.withTraceApp(ctx, sc, func(q *sqlc.Queries) error {
		if p.Enabled {
			if p.Provider == nil || prev == nil || !prev.Active || prev.Encrypted == "" {
				return domain.ErrTraceMissing
			}
			if err := lockTraceRevision(ctx, q, sc, *p.Provider, prev); err != nil {
				return err
			}
		}
		return setTracePolicy(ctx, q, sc, p)
	})
}

func (s *Store) DeleteTraceConfig(ctx context.Context, sc domain.Scope, name string) error {
	if len(domain.TraceSecrets(name)) == 0 {
		return domain.ErrTraceProvider
	}
	return s.withTraceApp(ctx, sc, func(q *sqlc.Queries) error {
		n, err := q.DeleteTraceConfig(ctx, sqlc.DeleteTraceConfigParams{Tenant: sc.Tenant, App: sc.App, Provider: name})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrTraceMissing
		}
		p, err := tracePolicy(ctx, q, sc)
		if err != nil {
			return err
		}
		if p.Provider == nil || *p.Provider != name {
			return nil
		}
		p.Enabled, p.Provider = false, nil
		return setTracePolicy(ctx, q, sc, p)
	})
}

func (s *Store) TraceRun(ctx context.Context, sc domain.Scope, source domain.TraceSource) (domain.TraceRunStatus, error) {
	var result domain.TraceRunStatus
	row, err := sqlc.New(s.Pool).TraceRunStatus(ctx, sqlc.TraceRunStatusParams{
		Tenant: sc.Tenant, App: sc.App, Kind: source.Kind, Source: source.ID, NodeID: source.Node,
	})
	if err != nil {
		return result, missing(err, domain.ErrTraceSource)
	}
	if source.Kind == "node" && source.Node != "" && source.Node != source.ID {
		return result, domain.ErrTraceNode
	}
	result = domain.TraceRunStatus{RunID: row.RunID, Status: row.State, SourceKind: source.Kind, SourceID: source.ID}
	if row.State == "not_collected" {
		return result, nil
	}
	if source.Node != "" && row.SpanID == "" && !(source.Kind == "node" && row.OwnerKind == "workflow") {
		return result, domain.ErrTraceNode
	}
	result.FrozenDestination(row.Provider, row.ProviderConfig)
	result.TraceID, result.TraceURL = &row.TraceID, row.TraceUrl
	if row.SpanUrl != "" {
		result.SpanURL = &row.SpanUrl
	}
	if row.ConfigRevision != "" {
		result.Revision = &row.ConfigRevision
	}
	result.CaptureContent, result.CaptureAgent = &row.CaptureContent, &row.CaptureAgent
	result.SpanCount, result.Attempts, result.ErrorCode = &row.SpanCount, &row.Attempts, row.ErrorCode
	if row.AcceptedAt.Valid {
		at := row.AcceptedAt.Time.UTC()
		format := "2006-01-02T15:04:05Z"
		if at.Nanosecond() != 0 {
			format = "2006-01-02T15:04:05.000000Z"
		}
		value := at.Format(format)
		result.AcceptedAt = &value
	}
	return result, nil
}
