package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func recordControlIssue(ctx context.Context, q *sqlc.Queries, tenant, ledger string, m control.Issue) error {
	b, err := json.Marshal(m.Details)
	if err != nil {
		return err
	}
	return q.RecordControlIssue(ctx, sqlc.RecordControlIssueParams{Tenant: tenant, Ledger: ledger, IssueKey: m.Key, Kind: m.Kind, Resource: m.Resource, ResourceID: m.ID, Details: b})
}

func (s *Store) BackfillInventory(ctx context.Context, in control.WorkspaceInventoryInput) (control.BackfillReport, error) {
	r := control.BackfillReport{Tenant: in.Tenant, Applied: true}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockRepairWorkspace(ctx, in.Tenant); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		l, err := lockInventory(ctx, q, in)
		if err != nil {
			return err
		}
		if l.Phase != "inventory" && l.Phase != "backfill" {
			return errors.New("backfill is closed after shadow validation starts")
		}
		r.Phase = l.Phase
		for _, space := range in.Spaces {
			if err := backfillSpace(ctx, q, l.ID, in.Source, space, &r); err != nil {
				return err
			}
		}
		open, err := q.CountOpenControlIssues(ctx, sqlc.CountOpenControlIssuesParams{Tenant: in.Tenant, Ledger: l.ID})
		if err != nil {
			return err
		}
		r.Issues = int(open)
		if open == 0 && l.Phase == "inventory" {
			r.Phase = "backfill"
			return expectTransition(q.CompleteControlBackfill(ctx, sqlc.CompleteControlBackfillParams{Tenant: in.Tenant, Version: l.CasVersion}))
		}
		return nil
	})
	return r, err
}

func backfillSpace(ctx context.Context, q *sqlc.Queries, ledger string, source control.Watermark, space control.LegacySpace, r *control.BackfillReport) error {
	tenant := r.Tenant
	issues, quarantine := space.Evidence()
	for _, issue := range issues {
		if err := recordControlIssue(ctx, q, tenant, ledger, issue); err != nil {
			return err
		}
	}
	for _, item := range quarantine {
		b, err := json.Marshal(item.Details)
		if err != nil {
			return err
		}
		if err := q.RecordControlQuarantine(ctx, sqlc.RecordControlQuarantineParams{Tenant: tenant, Ledger: ledger, Kind: item.Kind, Source: item.ID, Reason: item.Reason, Disposition: item.Disposition, Details: b}); err != nil {
			return err
		}
	}
	r.CountQuarantine(quarantine)
	if space.Owner == "" {
		return nil
	}

	rows, err := q.FindManagementSpace(ctx, sqlc.FindManagementSpaceParams{Tenant: tenant, Provision: space.Key, Remote: space.ID})
	if err != nil {
		return err
	}
	var id string
	if len(rows) == 0 {
		id, err = q.RegisterBackfillSpace(ctx, sqlc.RegisterBackfillSpaceParams{
			Tenant: tenant, OwnerID: space.Owner, Provision: space.Key, Remote: space.ID, Revision: space.Revision,
			Visibility: space.VisibilityMode(), Operation: space.Operation(tenant),
		})
		if err != nil {
			return err
		}
		r.Registered++
	} else {
		prior := rows[0]
		if len(rows) != 1 || prior.RemoteID != space.ID || prior.ProvisioningKey != space.Key || prior.OwnerID != space.Owner {
			return recordControlIssue(ctx, q, tenant, ledger, space.SpaceIssue("registration", "registration_conflict", control.Record{"provisioning_key": space.Key}))
		}
		if prior.KnowledgeSpaceRevision > space.Revision {
			return recordControlIssue(ctx, q, tenant, ledger, space.SpaceIssue("revision-drift", "revision_drift", control.Record{"existing_revision": prior.KnowledgeSpaceRevision, "inventory_revision": space.Revision}))
		}
		id = prior.ID
		if err = q.RefreshBackfillSpace(ctx, sqlc.RefreshBackfillSpaceParams{Tenant: tenant, Control: id, Revision: space.Revision, Visibility: space.VisibilityMode()}); err != nil {
			return err
		}
	}
	if err = q.BackfillControlRevision(ctx, sqlc.BackfillControlRevisionParams{Tenant: tenant, Control: id, Membership: source.Membership, Acl: source.SpaceACL, ExternalEpoch: source.External, Policy: source.Policy}); err != nil {
		return err
	}
	grant := func(account, role string) error {
		n, err := q.BackfillControlPermission(ctx, sqlc.BackfillControlPermissionParams{Tenant: tenant, Control: id, Account: account, OwnerID: space.Owner, Role: role})
		r.Granted += int(n)
		return err
	}
	if err = grant(space.Owner, "owner"); err != nil {
		return err
	}
	for _, p := range space.Permissions {
		if p.Account != "" && p.Account != space.Owner {
			if err = grant(p.Account, p.Role); err != nil {
				return err
			}
		}
	}
	return q.BackfillControlPolicy(ctx, sqlc.BackfillControlPolicyParams{Tenant: tenant, Control: id, Enabled: space.External != nil && *space.External})
}
