package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Store) ExternalTraceConfigs(ctx context.Context, sc domain.Scope) ([]domain.ExternalTraceConfig, error) {
	rows, err := s.Pool.Query(ctx, `SELECT provider,revision,enabled,capture_content FROM external_agent_tracing_configs WHERE tenant_id=$1 AND agent_id=$2 ORDER BY provider`, sc.Tenant, sc.Agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	configs := []domain.ExternalTraceConfig{}
	for rows.Next() {
		var c domain.ExternalTraceConfig
		if err = rows.Scan(&c.Provider, &c.Revision, &c.Enabled, &c.Capture); err != nil {
			return nil, err
		}
		configs = append(configs, c)
	}
	return configs, rows.Err()
}

func (s *Store) ExternalTraceConfig(ctx context.Context, sc domain.Scope, provider string) (*domain.ExternalTraceConfig, error) {
	c := domain.ExternalTraceConfig{Provider: provider}
	err := s.Pool.QueryRow(ctx, `SELECT revision,enabled,capture_content,encrypted_config::text FROM external_agent_tracing_configs WHERE tenant_id=$1 AND agent_id=$2 AND provider=$3`, sc.Tenant, sc.Agent, provider).Scan(&c.Revision, &c.Enabled, &c.Capture, &c.Encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &c, err
}

// The asset lock also serializes activation across different providers. A
// slow verification can never overwrite a newer revision or revive an asset.
func (s *Store) SaveExternalTraceConfig(ctx context.Context, sc domain.Scope, c domain.ExternalTraceConfig, remove bool) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalWriter(ctx, tx, sc, false); err != nil {
			return err
		}
		var revision int
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT revision FROM external_agent_tracing_configs WHERE tenant_id=$1 AND agent_id=$2 AND provider=$3),0)
    FROM external_agent_heads WHERE tenant_id=$1 AND agent_id=$2 AND deleted_at IS NULL FOR UPDATE`, sc.Tenant, sc.Agent, c.Provider).Scan(&revision)
		if err != nil {
			return externalNotFound(err)
		}
		if revision != c.Revision {
			return domain.ErrExternalConflict
		}
		if remove {
			_, err = tx.Exec(ctx, `DELETE FROM external_agent_tracing_configs WHERE tenant_id=$1 AND agent_id=$2 AND provider=$3 AND revision=$4`, sc.Tenant, sc.Agent, c.Provider, c.Revision)
			return err
		}
		if c.Enabled {
			if _, err = tx.Exec(ctx, `UPDATE external_agent_tracing_configs SET enabled=false WHERE tenant_id=$1 AND agent_id=$2 AND provider<>$3 AND enabled`, sc.Tenant, sc.Agent, c.Provider); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO external_agent_tracing_configs(id,tenant_id,agent_id,provider,encrypted_config,enabled,capture_content,revision,updated_at)
   VALUES(public.uuidv7(),$1,$2,$3,$4::jsonb,$5,$6,1,now())
   ON CONFLICT(tenant_id,agent_id,provider) DO UPDATE SET encrypted_config=excluded.encrypted_config,enabled=excluded.enabled,
   capture_content=excluded.capture_content,revision=external_agent_tracing_configs.revision+1,updated_at=now() WHERE external_agent_tracing_configs.revision=$7`,
			sc.Tenant, sc.Agent, c.Provider, c.Encrypted, c.Enabled, c.Capture, c.Revision)
		if err == nil && tag.RowsAffected() != 1 {
			return domain.ErrExternalConflict
		}
		return err
	})
}
