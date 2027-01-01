package repo

import (
	"context"
	"crypto/subtle"
	"errors"
	"maps"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// No transaction or tenant lock is held while the remote Card is fetched.
// Recheck the role and lifecycle in the transaction that actually writes.
func externalWriter(ctx context.Context, tx pgx.Tx, sc domain.Scope, allowEditor bool) error {
	var role string
	err := tx.QueryRow(ctx, `SELECT j.role FROM tenants t JOIN tenant_account_joins j ON j.tenant_id=t.id
 WHERE t.id=$1 AND t.status='normal' AND j.account_id=$2
 AND NOT EXISTS(SELECT 1 FROM external_agent_data_tombstones WHERE tenant_id=t.id AND owner_kind='tenant' AND owner_id=t.id::text)
 FOR UPDATE OF t,j`, sc.Tenant, sc.Account).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrForbidden
	}
	if err != nil {
		return err
	}
	if role != "owner" && role != "admin" && !(role == "editor" && allowEditor) {
		return domain.ErrForbidden
	}
	return nil
}

func externalWriteError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return domain.ErrExternalConflict
	}
	return err
}

func (s *Store) ExternalSecret(ctx context.Context, sc domain.Scope, revision, supplied string, keep bool) (domain.ExternalCredential, error) {
	var credential domain.ExternalCredential
	q := sqlc.New(s.Pool)
	if revision != "" {
		err := s.Pool.QueryRow(ctx, `SELECT coalesce(credential_ciphertext,'') FROM external_agent_connection_revisions
  WHERE tenant_id=$1 AND agent_id=$2 AND id=$3 AND secret_cleared_at IS NULL`, sc.Tenant, sc.Agent, revision).Scan(&credential.Sealed)
		if err != nil {
			return credential, externalNotFound(err)
		}
		if credential.Sealed != "" {
			public, err := q.TenantPublicKey(ctx, sc.Tenant)
			if err != nil {
				return credential, err
			}
			decrypt, err := s.credentialKeys().Decryptor(ctx, sc.Tenant, public)
			if err != nil {
				return credential, err
			}
			credential.Plain, err = decrypt(credential.Sealed)
			if err != nil {
				return credential, err
			}
			if keep || subtle.ConstantTimeCompare([]byte(credential.Plain), []byte(supplied)) == 1 {
				return credential, nil
			}
		}
	}
	if keep || supplied == "" {
		return credential, domain.ErrExternalInput
	}
	sealed, err := s.tenantEncrypt(ctx, q, sc.Tenant)(supplied)
	return domain.ExternalCredential{Plain: supplied, Sealed: sealed}, err
}

func (s *Store) SaveExternalVerification(ctx context.Context, sc domain.Scope, p domain.ExternalProof) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalWriter(ctx, tx, sc, false); err != nil {
			return err
		}
		if sc.Agent != "" {
			var current string
			err := tx.QueryRow(ctx, "SELECT active_connection_revision_id::text FROM external_agent_heads WHERE tenant_id=$1 AND agent_id=$2 AND deleted_at IS NULL FOR SHARE", sc.Tenant, sc.Agent).Scan(&current)
			if err != nil {
				return externalNotFound(err)
			}
			if current != p.Expected {
				return domain.ErrExternalConflict
			}
		}
		caps := maps.Clone(p.Capabilities)
		caps["connection_change_warnings"] = p.Warnings
		_, err := tx.Exec(ctx, `INSERT INTO external_agent_verifications
  (id,tenant_id,actor_id,agent_id,endpoint,interface_url,auth_type,credential_ciphertext,auth_check,
  agent_card,capabilities,fingerprint,expected_connection_revision_id,created_at,expires_at)
  VALUES($1,$2,$3,nullif($4,'')::uuid,$5,$6,$7,nullif($8,''),$9,$10,$11,$12,nullif($13,'')::uuid,$14,$15)`,
			p.ID, sc.Tenant, sc.Account, sc.Agent, p.Endpoint, p.Interface, p.Auth, p.Sealed, p.AuthCheck, p.Card, caps, p.Fingerprint, p.Expected, p.Created, p.Expires)
		return err
	})
}

func consumeExternalProof(ctx context.Context, tx pgx.Tx, sc domain.Scope, v domain.ExternalSave) (domain.ExternalProof, error) {
	var p domain.ExternalProof
	var agent string
	err := tx.QueryRow(ctx, `SELECT id::text,coalesce(agent_id::text,''),endpoint,interface_url,auth_type,
 coalesce(credential_ciphertext,''),auth_check,agent_card,capabilities-'connection_change_warnings',
 fingerprint,coalesce(expected_connection_revision_id::text,''),created_at FROM external_agent_verifications
 WHERE id=$1 AND tenant_id=$2 AND actor_id=$3 AND consumed_at IS NULL AND expires_at>clock_timestamp() AT TIME ZONE 'UTC' FOR UPDATE`,
		v.Verification, sc.Tenant, sc.Account).Scan(&p.ID, &agent, &p.Endpoint, &p.Interface, &p.Auth, &p.Sealed, &p.AuthCheck, &p.Card, &p.Capabilities, &p.Fingerprint, &p.Expected, &p.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, domain.ErrExternalInput
	}
	if err != nil {
		return p, err
	}
	if agent != sc.Agent || p.Expected != v.Expected {
		return p, domain.ErrExternalInput
	}
	_, err = tx.Exec(ctx, `UPDATE external_agent_verifications SET consumed_at=clock_timestamp(),credential_ciphertext=NULL
 WHERE id=$1 AND tenant_id=$2 AND actor_id=$3`, p.ID, sc.Tenant, sc.Account)
	return p, err
}

func saveExternalRevision(ctx context.Context, tx pgx.Tx, sc domain.Scope, rev string, p domain.ExternalProof) error {
	_, err := tx.Exec(ctx, `INSERT INTO external_agent_connection_revisions
 (id,tenant_id,agent_id,endpoint,interface_url,auth_type,credential_ciphertext,agent_card,capabilities,fingerprint,
 auth_check,created_by,verified_at,profile,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,nullif($7,''),$8,$9,$10,$11,$12,$13,$14,now())`,
		rev, sc.Tenant, sc.Agent, p.Endpoint, p.Interface, p.Auth, p.Sealed, p.Card, p.Capabilities, p.Fingerprint, p.AuthCheck, sc.Account, p.Created, domain.ExternalProfile)
	return err
}
