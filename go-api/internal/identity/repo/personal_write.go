package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) PersonalCreationByKey(ctx context.Context, account, key, fingerprint string) (string, error) {
	r, err := sqlc.New(s.pool).PersonalCreationByKey(ctx, sqlc.PersonalCreationByKeyParams{Account: account, RetryKey: key, Fingerprint: fingerprint})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !r.Matches {
		return "", domain.ErrPersonalReplay
	}
	return r.ID, nil
}

func (s *Store) CreatePersonal(ctx context.Context, account string, in domain.PersonalCreation, visible []domain.PersonalResource) (domain.PersonalDetails, bool, error) {
	var out domain.PersonalDetails
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.InsertPersonalToken(ctx, sqlc.InsertPersonalTokenParams{
			Token: in.ID, DisplayName: in.Name, Digest: in.Digest, Suffix: in.LastFour, Days: int32(in.Days), ResourceMode: in.Scopes.ResourceMode,
			WorkspaceMode: in.Scopes.WorkspaceMode, RetryKey: in.Key, Fingerprint: in.Fingerprint, Account: account,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			if in.Key == nil {
				return domain.ErrSession
			}
			return nil
		}
		if err = replacePersonalScopes(ctx, q, account, in.ID, in.Scopes, visible); err != nil {
			return err
		}
		rows, err := personalRows(ctx, q, sqlc.PersonalTokenPageParams{Account: account, Token: in.ID, PageSize: 1})
		if err != nil {
			return err
		}
		out = rows[0]
		return nil
	})
	return out, out.Token.ID != "" && err == nil, err
}

func (s *Store) UpdatePersonal(ctx context.Context, account, token string, in domain.PersonalChange, visible []domain.PersonalResource) (domain.PersonalDetails, error) {
	var detail domain.PersonalDetails
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r, err := q.LockPersonalEdit(ctx, sqlc.LockPersonalEditParams{Account: account, Token: token})
		if err != nil {
			return notFound(err, domain.ErrPersonalMissing)
		}
		if r.Expired {
			return domain.ErrPersonalExpired
		}
		if in.Version != r.Version {
			return domain.ErrPersonalConflict
		}
		args := sqlc.UpdatePersonalTokenParams{Token: token, Account: account, OriginalVersion: in.Version, DisplayName: in.Name}
		if in.Scopes != nil {
			if err = replacePersonalScopes(ctx, q, account, token, *in.Scopes, visible); err != nil {
				return err
			}
			args.ResourceMode, args.WorkspaceMode = in.Scopes.ResourceMode, in.Scopes.WorkspaceMode
		}
		n, err := q.UpdatePersonalToken(ctx, args)
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrPersonalConflict
		}
		rows, err := personalRows(ctx, q, sqlc.PersonalTokenPageParams{Account: account, Token: token, PageSize: 1})
		if err != nil {
			return err
		}
		detail = rows[0]
		return nil
	})
	return detail, err
}

// Keep existing grants and their display snapshots, including unavailable
// entries. Only new grants require current visibility. The caller locks or
// inserts the token first, serializing this diff with edits and revocations.
func replacePersonalScopes(ctx context.Context, q *sqlc.Queries, account, token string, want domain.PersonalScopes, visible []domain.PersonalResource) error {
	before, err := q.PersonalGrantRows(ctx, sqlc.PersonalGrantRowsParams{Token: token, Account: account})
	if err != nil {
		return err
	}
	existing := map[domain.PersonalRef]bool{}
	workspaces := map[string]bool{}
	for _, r := range before {
		if r.Kind == "" {
			workspaces[r.Tenant] = true
			if !slices.Contains(want.Workspaces, r.Tenant) {
				if err = q.DeletePersonalWorkspace(ctx, sqlc.DeletePersonalWorkspaceParams{Account: account, Token: token, Tenant: r.Tenant}); err != nil {
					return err
				}
			}
		} else {
			ref := domain.PersonalRef{Kind: r.Kind, ID: r.Resource}
			existing[ref] = true
			if !slices.Contains(want.Resources, ref) {
				if err = q.DeletePersonalResource(ctx, sqlc.DeletePersonalResourceParams{Account: account, Token: token, Kind: r.Kind, Resource: r.Resource}); err != nil {
					return err
				}
			}
		}
	}
	candidates := map[domain.PersonalRef]domain.PersonalResource{}
	for _, r := range visible {
		if r.Available {
			candidates[r.PersonalRef] = r
		}
	}
	for _, ref := range want.Resources {
		if existing[ref] {
			continue
		}
		item, ok := candidates[ref]
		if !ok {
			return domain.ErrPersonalResource
		}
		n, err := q.AddPersonalResource(ctx, sqlc.AddPersonalResourceParams{ID: uuid.NewString(), Token: token, Account: account, Resource: ref.ID, Kind: ref.Kind, Tenant: item.Tenant, DisplayName: item.Name, ParentApp: item.Parent})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrPersonalResource
		}
	}
	for _, id := range want.Workspaces {
		if workspaces[id] {
			continue
		}
		n, err := q.AddPersonalWorkspace(ctx, sqlc.AddPersonalWorkspaceParams{ID: uuid.NewString(), Token: token, Account: account, Tenant: id})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrPersonalWorkspace
		}
	}
	return nil
}
