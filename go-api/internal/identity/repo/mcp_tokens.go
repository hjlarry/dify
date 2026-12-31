package repo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func mcpExpiry(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func addMCPRefresh(ctx context.Context, q *sqlc.Queries, id string, secrets domain.MCPSecrets) error {
	return q.CreateMCPRefresh(ctx, sqlc.CreateMCPRefreshParams{ID: uuid.NewString(), GrantID: id, Digest: secrets.RefreshDigest, ExpiresAt: mcpExpiry(secrets.RefreshExpiry)})
}

func addMCPBearer(ctx context.Context, q *sqlc.Queries, grant sqlc.LockMCPGrantRow, r domain.MCPResource, secrets domain.MCPSecrets) error {
	workspace := grant.Workspace
	if grant.Tenant == "" {
		workspace = "All workspaces"
	}
	return q.CreateMCPBearer(ctx, sqlc.CreateMCPBearerParams{ID: uuid.NewString(), GrantID: grant.ID, Account: grant.Account, Email: grant.Email, ClientID: r.TokenClient(), Label: domain.MCPDeviceLabel(grant.Name, workspace, grant.ID), Digest: secrets.AccessDigest, ExpiresAt: mcpExpiry(secrets.AccessExpiry)})
}

// Serialize the capacity check per account. Install the exact limits before
// replacing the prior grants so an interrupted sign-in leaves them intact.
func (s *Store) ConnectMCP(ctx context.Context, in domain.MCPConnect) (domain.MCPTokenUpdate, error) {
	var out domain.MCPTokenUpdate
	code := in.Code
	tenant := ""
	if code.TenantID != nil {
		tenant = *code.TenantID
	}
	out.Scope = strings.Join(code.Scopes, " ")
	if out.Scope == "" {
		out.Scope = in.Resource.Scopes[0]
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		account, err := q.LockMCPAuthorizingAccount(ctx, sqlc.LockMCPAuthorizingAccountParams{Tenant: tenant, Account: code.AccountID})
		if err != nil {
			return notFound(err, domain.ErrMCPInvalidCode)
		}
		if !account.Active {
			return domain.ErrMCPInvalidCode
		}
		args := sqlc.CountOtherMCPConnectionsParams{Account: code.AccountID, Resources: in.Resource.Paths(), Tenant: tenant, ClientRef: code.ClientRef}
		count, err := q.CountOtherMCPConnections(ctx, args)
		if err != nil {
			return err
		}
		if count >= domain.MCPSignInLimit {
			return domain.ErrMCPSignInCap
		}
		touched, err := q.TouchMCPClient(ctx, sqlc.TouchMCPClientParams{ClientID: code.ClientID, ClientRef: code.ClientRef})
		if err != nil {
			return err
		}
		if touched != 1 {
			return domain.ErrMCPInvalidCode
		}
		previous, err := q.LockReplacedMCPGrants(ctx, sqlc.LockReplacedMCPGrantsParams{Account: args.Account, Resources: args.Resources, Tenant: tenant, ClientRef: args.ClientRef})
		if err != nil {
			return err
		}
		if err = q.CreateMCPGrant(ctx, sqlc.CreateMCPGrantParams{GrantID: in.GrantID, Tenant: tenant, Account: code.AccountID, Resource: in.Resource.Path, Scope: out.Scope, Name: code.ClientName, ClientRef: code.ClientRef, ExpiresAt: mcpExpiry(in.Secrets.RefreshExpiry)}); err != nil {
			return err
		}
		if in.Resource.Path == domain.KnowledgeResource {
			if tenant == "" || len(code.Limits) == 0 {
				return domain.ErrMCPInvalidCode
			}
			if err = q.AddMCPKnowledgeSpaces(ctx, sqlc.AddMCPKnowledgeSpacesParams{Tenant: tenant, GrantID: in.GrantID, ControlIds: code.Limits}); err != nil {
				return err
			}
		}
		grant := sqlc.LockMCPGrantRow{ID: in.GrantID, Account: code.AccountID, Tenant: tenant, Name: code.ClientName, Email: account.Email, Workspace: account.Workspace}
		if err = addMCPBearer(ctx, q, grant, in.Resource, in.Secrets); err != nil {
			return err
		}
		if err = addMCPRefresh(ctx, q, in.GrantID, in.Secrets); err != nil {
			return err
		}
		out.Replaced = previous
		for _, id := range previous {
			digests, err := revokeGrant(ctx, q, sqlc.LockOAuthGrantParams{GrantID: id, Account: code.AccountID})
			if err != nil {
				return err
			}
			out.Invalidated = append(out.Invalidated, digests...)
		}
		return nil
	})
	if err != nil {
		return domain.MCPTokenUpdate{}, err
	}
	return out, nil
}

func (s *Store) MCPRefreshGrant(ctx context.Context, digest string) (string, string, error) {
	grant, err := sqlc.New(s.pool).MCPRefreshGrant(ctx, digest)
	return grant.ID, grant.Resource, notFound(err, domain.ErrMCPRefresh)
}

func (s *Store) RevokeMCP(ctx context.Context, grant, digest string) (domain.MCPRevocation, error) {
	var out domain.MCPRevocation
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if grant == "" {
			found, err := q.FindMCPTokenGrant(ctx, digest)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			grant = found
		}
		row, err := q.LockMCPGrant(ctx, grant)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		switch row.Resource {
		case domain.OpenAPIResource, domain.KnowledgeResource, domain.OriginalKnowledgeResource:
			out.GrantID, out.Resource = row.ID, row.Resource
			out.Invalidated, err = revokeGrant(ctx, q, sqlc.LockOAuthGrantParams{Account: row.Account, GrantID: row.ID})
			return err
		}
		return nil
	})
	if err != nil {
		return domain.MCPRevocation{}, err
	}
	return out, nil
}

// Acquire the grant before its refresh and bearer rows, as in disconnect.
// Reuse of an already rotated token must commit the revocation even though
// the caller receives invalid_grant.
func (s *Store) RotateMCP(ctx context.Context, in domain.MCPRotation) (domain.MCPTokenUpdate, error) {
	var out domain.MCPTokenUpdate
	reused := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		grant, err := q.LockMCPGrant(ctx, in.GrantID)
		if err != nil {
			return notFound(err, domain.ErrMCPRefresh)
		}
		if !in.Resource.Matches(grant.Resource) {
			return domain.ErrMCPRefresh
		}
		args := sqlc.LockMCPRefreshParams{GrantID: grant.ID, Digest: in.RefreshDigest}
		token, err := q.LockMCPRefresh(ctx, args)
		if err != nil {
			return notFound(err, domain.ErrMCPRefresh)
		}
		if grant.Client == "" || grant.Client != in.ClientID {
			return domain.ErrMCPRefreshOwner
		}
		if token.Used {
			reused = true
			out.Invalidated, err = revokeGrant(ctx, q, sqlc.LockOAuthGrantParams{Account: grant.Account, GrantID: grant.ID})
			return err
		}
		if token.Expired || !grant.Active {
			return domain.ErrMCPRefreshInactive
		}
		if !in.CorrectResource {
			return domain.ErrMCPTarget
		}
		if err = q.MarkMCPRefreshUsed(ctx, sqlc.MarkMCPRefreshUsedParams(args)); err != nil {
			return err
		}
		bearer, err := q.LockMCPBearer(ctx, grant.ID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			err = addMCPBearer(ctx, q, grant, in.Resource, in.Secrets)
		case err == nil:
			if bearer.Digest != "" {
				out.Invalidated = []string{bearer.Digest}
			}
			err = q.RotateMCPBearer(ctx, sqlc.RotateMCPBearerParams{ID: bearer.ID, Digest: in.Secrets.AccessDigest, ExpiresAt: mcpExpiry(in.Secrets.AccessExpiry)})
		}
		if err != nil {
			return err
		}
		if err = addMCPRefresh(ctx, q, grant.ID, in.Secrets); err != nil {
			return err
		}
		if err = q.PurgeExpiredMCPRefresh(ctx, grant.ID); err != nil {
			return err
		}
		out.Scope = grant.Scope
		return q.ExtendMCPGrant(ctx, sqlc.ExtendMCPGrantParams{GrantID: grant.ID, ExpiresAt: mcpExpiry(in.Secrets.RefreshExpiry)})
	})
	if err != nil {
		return domain.MCPTokenUpdate{}, err
	}
	if reused {
		return out, domain.ErrMCPRefreshReused
	}
	return out, nil
}
