package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// IssueSpace signs locally while holding the same revision lock used by
// revocation. No network requests occur in the transaction. A failed audit
// rolls back the entire issuance and no token crosses this boundary.
func (s *Store) IssueSpace(ctx context.Context, a domain.SpaceAccess, sign domain.SignSpace) (domain.SpaceGrant, error) {
	var result domain.SpaceGrant
	policy, err := a.Policy()
	if err != nil {
		return result, err
	}
	if s.Pool == nil || sign == nil {
		return result, domain.ErrSpaceDisabled
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.ShareSpaceWorkspace(ctx, a.Tenant); err != nil {
			return missing(err, domain.ErrSpaceDisabled)
		}
		if _, err := q.ActiveSpaceCutover(ctx, a.Tenant); err != nil {
			return missing(err, domain.ErrSpaceDisabled)
		}
		if a.Channel != "interactive" {
			if _, err := q.ShareGrantApp(ctx, sqlc.ShareGrantAppParams{Tenant: a.Tenant, App: a.App}); err != nil {
				return missing(err, domain.ErrSpaceDenied)
			}
		}
		rev, err := q.LockSpaceRevision(ctx, sqlc.LockSpaceRevisionParams{Tenant: a.Tenant, Control: a.Control})
		if err != nil {
			return missing(err, domain.ErrSpaceDisabled)
		}
		if policy.Query() {
			pending, err := q.SpaceAvailabilityPending(ctx, sqlc.SpaceAvailabilityPendingParams{Tenant: a.Tenant, Control: a.Control})
			if err != nil {
				return err
			}
			if pending {
				return domain.ErrSpaceDisabled
			}
		}
		if a.Connection != "" {
			if _, err = q.ShareKnowledgeGrantSpace(ctx, sqlc.ShareKnowledgeGrantSpaceParams{GrantID: a.Connection, Actor: a.User, Tenant: a.Tenant, Control: a.Control, Resource: identity.KnowledgeResource}); err != nil {
				return missing(err, domain.ErrSpaceDenied)
			}
		} else if _, err = retrievalRole(ctx, q, a.Caller); err != nil {
			return domain.ErrSpaceDenied
		}
		var space string
		if a.Channel == "interactive" {
			space, err = q.IssuablePreviewSpace(ctx, sqlc.IssuablePreviewSpaceParams{Tenant: a.Tenant, Control: a.Control, Actor: a.User})
		} else {
			space, err = q.IssuableAppSpace(ctx, sqlc.IssuableAppSpaceParams{Tenant: a.Tenant, Control: a.Control, App: a.App, Channel: a.Channel})
		}
		if err != nil {
			return missing(err, domain.ErrSpaceDenied)
		}
		v, err := sign(domain.SpaceRevision{Space: space, Membership: rev.MembershipEpoch, ACL: rev.SpaceAclEpoch, External: rev.ExternalAccessEpoch, Policy: rev.ContentPolicyRevision})
		if err != nil {
			return err
		}
		if !v.Grant.ValidFor(a) || v.Grant.Space != space {
			return domain.ErrSpaceDenied
		}
		n, err := q.RecordSpaceGrant(ctx, sqlc.RecordSpaceGrantParams{ID: uuid.NewString(), Tenant: a.Tenant, Control: a.Control, GrantID: v.ID, TraceID: v.Grant.Trace, Subject: v.Subject, Channel: a.Channel, Summary: v.Reservation, Issued: pgtype.Timestamp{Time: v.Issued, Valid: true}, Expires: pgtype.Timestamp{Time: v.Expires, Valid: true}})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrSpaceDisabled
		}
		n, err = q.AuditSpaceGrant(ctx, sqlc.AuditSpaceGrantParams{ID: uuid.NewString(), Tenant: a.Tenant, Control: a.Control, TraceID: v.Grant.Trace, JtiHash: v.Hash, Summary: v.Audit})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrSpaceDisabled
		}
		result = v.Grant
		return nil
	})
	if err != nil {
		return domain.SpaceGrant{}, err
	}
	return result, nil
}

func (s *Store) ActiveSpaceImageKey(ctx context.Context, tenant, key string) (bool, error) {
	return sqlc.New(s.Pool).ActiveSpaceImageKey(ctx, sqlc.ActiveSpaceImageKeyParams{Tenant: tenant, Credential: key})
}
