package repo

import (
	"context"
	"errors"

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
		if a.Channel != "interactive" && a.Channel != "service" {
			if _, err := q.ShareGrantApp(ctx, sqlc.ShareGrantAppParams{Tenant: a.Tenant, App: a.App}); err != nil {
				return missing(err, domain.ErrSpaceDenied)
			}
		}
		rev, err := lockGrantRevision(ctx, q, a)
		if err != nil {
			return err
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
		v, err := sign(rev)
		if err != nil {
			return err
		}
		if !v.Grant.ValidFor(a) || v.Grant.Space != rev.Space {
			return domain.ErrSpaceDenied
		}
		// Namespace batches use the first space for audit provenance only.
		if a.RenewTrace != "" {
			n, err := q.RenewSpaceGrant(ctx, sqlc.RenewSpaceGrantParams{
				Tenant: a.Tenant, Control: a.Control, GrantID: v.ID, TraceID: a.RenewTrace,
				Subject: v.Subject, Channel: a.Channel, Summary: v.Reservation,
				Issued: pgtype.Timestamp{Time: v.Issued, Valid: true}, Expires: pgtype.Timestamp{Time: v.Expires, Valid: true},
			})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrSpaceDenied
			}
		} else if len(a.Batch) == 0 {
			n, err := q.RecordSpaceGrant(ctx, sqlc.RecordSpaceGrantParams{ID: uuid.NewString(), Tenant: a.Tenant, Control: a.Control, GrantID: v.ID, TraceID: v.Grant.Trace, Subject: v.Subject, Channel: a.Channel, Summary: v.Reservation, Issued: pgtype.Timestamp{Time: v.Issued, Valid: true}, Expires: pgtype.Timestamp{Time: v.Expires, Valid: true}})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrSpaceDisabled
			}

		}
		n, err := q.AuditSpaceGrant(ctx, sqlc.AuditSpaceGrantParams{ID: uuid.NewString(), Tenant: a.Tenant, Control: a.Control, TraceID: v.Grant.Trace, JtiHash: v.Hash, Summary: v.Audit, Remote: v.Grant.Space})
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

func lockGrantRevision(ctx context.Context, q *sqlc.Queries, a domain.SpaceAccess) (domain.SpaceRevision, error) {
	if a.Connection != "" {
		return lockKnowledgeRevision(ctx, q, a)
	}
	if len(a.SummarySpaces) > 0 {
		return shareSummaryRevision(ctx, q, a)
	}
	rev, err := q.LockSpaceRevision(ctx, sqlc.LockSpaceRevisionParams{Tenant: a.Tenant, Control: a.Control})
	if err != nil {
		return domain.SpaceRevision{}, missing(err, domain.ErrSpaceDisabled)
	}
	if a.Product {
		return authorizeProduct(ctx, q, a, rev)
	}
	if a.OpenFiles {
		enabled, err := q.MCPKnowledgeSwitch(ctx, a.Tenant)
		if err != nil {
			return domain.SpaceRevision{}, err
		}
		if !enabled {
			return domain.SpaceRevision{}, domain.ErrSpaceDenied
		}
		choices, err := q.MCPKnowledgeChoices(ctx, sqlc.MCPKnowledgeChoicesParams{Tenant: a.Tenant, Account: a.User, ControlIds: []string{a.Control}})
		if err != nil {
			return domain.SpaceRevision{}, err
		}
		if len(choices) != 1 || !choices[0].Enabled {
			return domain.SpaceRevision{}, domain.ErrSpaceDenied
		}
	} else if _, err = retrievalRole(ctx, q, a.Caller); err != nil {
		return domain.SpaceRevision{}, domain.ErrSpaceDenied
	}
	var space string
	if a.Channel == "interactive" {
		space, err = q.IssuablePreviewSpace(ctx, sqlc.IssuablePreviewSpaceParams{Tenant: a.Tenant, Control: a.Control, Actor: a.User})
	} else {
		space, err = q.IssuableAppSpace(ctx, sqlc.IssuableAppSpaceParams{Tenant: a.Tenant, Control: a.Control, App: a.App, Channel: a.Channel})
	}
	if err != nil {
		return domain.SpaceRevision{}, missing(err, domain.ErrSpaceDenied)
	}
	return domain.SpaceRevision{Space: space, Membership: rev.MembershipEpoch, ACL: rev.SpaceAclEpoch, External: rev.ExternalAccessEpoch, Policy: rev.ContentPolicyRevision}, nil

}

func lockKnowledgeRevision(ctx context.Context, q *sqlc.Queries, a domain.SpaceAccess) (domain.SpaceRevision, error) {
	controls := a.Batch
	if len(controls) == 0 {
		controls = []string{a.Control}
	}
	rows, err := q.LockKnowledgeGrantSpaces(ctx, sqlc.LockKnowledgeGrantSpacesParams{GrantID: a.Connection, Actor: a.User, Tenant: a.Tenant, Controls: controls, Resource: identity.KnowledgeResource})
	if err != nil {
		return domain.SpaceRevision{}, err
	}
	if len(rows) != len(controls) {
		return domain.SpaceRevision{}, domain.ErrSpaceDenied
	}
	rev := domain.SpaceRevision{Space: rows[0].Space}
	for i, row := range rows {
		if row.Control != controls[i] || min(row.MembershipEpoch, row.SpaceAclEpoch, row.ExternalAccessEpoch, row.ContentPolicyRevision) < 0 {
			return domain.SpaceRevision{}, domain.ErrSpaceDenied
		}
		rev.Membership = max(rev.Membership, row.MembershipEpoch)
		rev.ACL = max(rev.ACL, row.SpaceAclEpoch)
		rev.External = max(rev.External, row.ExternalAccessEpoch)
		rev.Policy = max(rev.Policy, row.ContentPolicyRevision)
		if len(a.Batch) > 0 {
			rev.Spaces = append(rev.Spaces, row.Space)
		}
	}
	return rev, nil
}

func (s *Store) AuditLifecycle(ctx context.Context, a domain.LifecycleScope, hash string, summary []byte) error {
	if s.Pool == nil || a.Action() == "" {
		return domain.ErrSpaceDenied
	}
	n, err := sqlc.New(s.Pool).AuditSpaceGrant(ctx, sqlc.AuditSpaceGrantParams{ID: uuid.NewString(), Tenant: a.Tenant, Control: a.Control, Remote: a.Remote, TraceID: a.Trace, JtiHash: hash, Summary: summary})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrSpaceDenied
	}
	return nil
}

func shareSummaryRevision(ctx context.Context, q *sqlc.Queries, a domain.SpaceAccess) (domain.SpaceRevision, error) {
	rows, err := q.ShareSummarySpaces(ctx, sqlc.ShareSummarySpacesParams{Tenant: a.Tenant, Actor: a.User, Controls: a.Batch})
	if err != nil {
		return domain.SpaceRevision{}, err
	}
	if len(rows) != len(a.Batch) {
		return domain.SpaceRevision{}, domain.ErrSpaceDenied
	}
	byControl := make(map[string]string, len(rows))
	rev := domain.SpaceRevision{Space: a.SummarySpaces[0]}
	for _, row := range rows {
		if min(row.MembershipEpoch, row.SpaceAclEpoch, row.ExternalAccessEpoch, row.ContentPolicyRevision) < 0 {
			return domain.SpaceRevision{}, domain.ErrSpaceDenied
		}
		byControl[row.Control] = row.Space
		rev.Membership = max(rev.Membership, row.MembershipEpoch)
		rev.ACL = max(rev.ACL, row.SpaceAclEpoch)
		rev.External = max(rev.External, row.ExternalAccessEpoch)
		rev.Policy = max(rev.Policy, row.ContentPolicyRevision)
	}
	for i, id := range a.Batch {
		if byControl[id] != a.SummarySpaces[i] {
			return domain.SpaceRevision{}, domain.ErrSpaceDenied
		}
		rev.Spaces = append(rev.Spaces, byControl[id])
	}
	return rev, nil
}

func authorizeProduct(ctx context.Context, q *sqlc.Queries, a domain.SpaceAccess, r sqlc.LockSpaceRevisionRow) (domain.SpaceRevision, error) {
	var rev = domain.SpaceRevision{Membership: r.MembershipEpoch, ACL: r.SpaceAclEpoch, External: r.ExternalAccessEpoch, Policy: r.ContentPolicyRevision}
	if a.Channel == "service" {
		row, err := q.AuthorizeProductKey(ctx, sqlc.AuthorizeProductKeyParams{Tenant: a.Tenant, Control: a.Control, Credential: a.User})
		if err != nil {
			return rev, missing(err, domain.ErrProductAccess)
		}
		rev.Space, rev.Revision = row.Remote, row.KnowledgeSpaceRevision
		return rev, nil
	}
	row, err := q.AdministerSpace(ctx, sqlc.AdministerSpaceParams{Tenant: a.Tenant, Actor: a.User, Control: a.Control})
	if err != nil {
		return rev, missing(err, domain.ErrProductSpace)
	}
	policy, err := a.Policy()
	if err != nil {
		return rev, err
	}
	subject := domain.SpaceSubject{Tenant: a.Tenant, Account: a.User, Control: a.Control, Permissions: a.Permissions}
	if err := subject.Authorize(row.LocalRole, policy.Permission); err != nil {
		return rev, err
	}
	if row.State != "active" || row.Remote == "" {
		return rev, domain.ErrProductOperation
	}
	rev.Space, rev.Revision = row.Remote, row.KnowledgeSpaceRevision
	return rev, nil
}

// ProductCredential accepts dataset keys only. Legacy resource tokens and
// per-dataset bindings cannot stand in for a KnowledgeFS space authorization.
func (s *Store) ProductCredential(ctx context.Context, token string) (domain.Caller, error) {
	var caller domain.Caller
	if token == "" {
		return caller, identity.ErrNoBearer
	}
	q := sqlc.New(s.Pool)
	key, err := q.ProductToken(ctx, token)
	if err != nil {
		return caller, missing(err, identity.ErrInvalidKey)
	}
	if key.Tenant == "" {
		return caller, domain.ErrProductCredential
	}
	caller = domain.Caller{Tenant: key.Tenant, User: key.Credential, Role: "dataset"}
	return caller, q.TouchDatasetKey(ctx, sqlc.TouchDatasetKeyParams{Tenant: key.Tenant, Credential: key.Credential})
}

func (s *Store) ProductSpace(ctx context.Context, key domain.Caller, control string) (string, error) {
	if id, err := uuid.Parse(control); err != nil || id.String() != control {
		return "", domain.ErrProductCredential
	}
	q := sqlc.New(s.Pool)
	params := sqlc.AuthorizeProductKeyParams{Tenant: key.Tenant, Control: control, Credential: key.User}
	row, err := q.AuthorizeProductKey(ctx, params)
	if !errors.Is(err, pgx.ErrNoRows) {
		return row.Remote, err
	}
	known, err := q.ProductKeyRegistration(ctx, sqlc.ProductKeyRegistrationParams{Tenant: key.Tenant, Control: control, Credential: key.User})
	if err != nil {
		return "", err
	}
	if !known {
		return "", domain.ErrProductCredential
	}
	return "", domain.ErrProductAccess
}
