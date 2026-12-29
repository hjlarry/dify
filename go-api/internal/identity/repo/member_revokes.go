package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type spaceGrant struct{ principal, id string }

// Grants have both a reservation and an audit. Normalize UUIDs before
// deduplicating, and reject reservations that disagree with their summary.
func interactiveGrants(tenant, control string, subjects []string, rows []sqlc.InteractiveSpaceGrantsRow) ([]spaceGrant, error) {
	seen := map[string]string{}
	bySubject := map[string][]string{}
	for _, row := range rows {
		var summary struct {
			Subject      string  `json:"subject"`
			Caller       string  `json:"caller_kind"`
			Grant        *string `json:"grant_id"`
			Operation    string  `json:"operation_id"`
			ResourceType string  `json:"resource_type"`
			ResourceID   string  `json:"resource_id"`
			Namespace    string  `json:"namespace_id"`
			Control      string  `json:"control_space_id"`
		}
		if json.Unmarshal(row.Summary, &summary) != nil || summary.Subject != row.Principal || strings.TrimSpace(summary.Subject) == "" || summary.Caller != "interactive" {
			return nil, domain.ErrUnavailable
		}
		grant := row.Reservation
		if grant == "" {
			if summary.Grant == nil {
				return nil, domain.ErrUnavailable
			}
			// Batch namespace audits use a space only for provenance.
			if summary.Operation == "batchKnowledgeSpaceProductSummaries" && summary.ResourceType == "namespace" &&
				summary.ResourceID == tenant && summary.Namespace == tenant && summary.Control == control {
				continue
			}
			grant = *summary.Grant
		}
		parsed, err := uuid.Parse(grant)
		if err != nil {
			return nil, domain.ErrUnavailable
		}
		grant = parsed.String()
		if owner, ok := seen[grant]; ok {
			if owner != summary.Subject {
				return nil, domain.ErrUnavailable
			}
			continue
		}
		seen[grant] = summary.Subject
		bySubject[summary.Subject] = append(bySubject[summary.Subject], grant)
	}
	if len(subjects) == 0 {
		subjects = slices.Sorted(maps.Keys(bySubject))
	}
	grants := make([]spaceGrant, 0, len(seen))
	for _, subject := range subjects {
		for _, id := range bySubject[subject] {
			grants = append(grants, spaceGrant{subject, id})
		}
	}
	if len(grants) != len(seen) {
		return nil, domain.ErrUnavailable
	}
	return grants, nil
}

func queueMemberRevokes(ctx context.Context, q *sqlc.Queries, tenant string, spaces []sqlc.LockMembershipSpacesRow, accounts []string, reason string) error {
	if len(accounts) == 0 && reason != "workspace_rbac_role_changed" {
		return domain.ErrUnavailable
	}
	subjects := make([]string, len(accounts))
	for i, id := range accounts {
		subjects[i] = "dify-account:" + id
	}
	for _, space := range spaces {
		rows, err := q.InteractiveSpaceGrants(ctx, sqlc.InteractiveSpaceGrantsParams{Tenant: tenant, Control: space.ID, Subjects: subjects})
		if err != nil {
			return err
		}
		grants, err := interactiveGrants(tenant, space.ID, subjects, rows)
		if err != nil {
			return err
		}
		if len(grants) == 0 {
			continue
		}
		if space.Remote == "" {
			return domain.ErrUnavailable
		}
		last, err := q.ReserveMembershipRevokes(ctx, sqlc.ReserveMembershipRevokesParams{Tenant: tenant, Control: space.ID, Amount: int64(len(grants))})
		if err != nil {
			return err
		}
		commands := make([]map[string]any, 0, len(grants))
		for i, grant := range grants {
			seq := last - int64(len(grants)-1-i)
			event := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("dify-kfs-revoke:%s:%s:%s:%d", tenant, space.ID, grant.id, seq)))
			key := fmt.Sprintf("kfs-revoke:%s:%d:%s", space.ID, seq, grant.id)
			commands = append(commands, map[string]any{
				"schema_version": 1, "idempotency_key": key, "expected_revision": space.KnowledgeSpaceRevision,
				"event_id": event.String(), "grant_id": grant.id, "knowledge_space_id": space.Remote, "principal": grant.principal,
				"reason_code": reason, "revoke_sequence": seq,
			})
		}
		payload, err := json.Marshal(commands)
		if err != nil {
			return err
		}
		n, err := q.QueueMembershipRevokes(ctx, sqlc.QueueMembershipRevokesParams{Tenant: tenant, Control: space.ID, Commands: payload,
			Version: space.ResourceVersion, Revision: space.KnowledgeSpaceRevision})
		if err != nil {
			return err
		}
		if n != int64(len(commands)) {
			return domain.ErrUnavailable
		}
	}
	return nil
}
