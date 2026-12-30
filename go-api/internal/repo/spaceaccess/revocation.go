// Package spaceaccess writes KnowledgeFS authorization changes in the
// caller's transaction, beside the membership or application mutation.
package spaceaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

var ErrInconsistent = errors.New("inconsistent knowledge space grant state")

type Space struct {
	ID, Remote                              string
	KnowledgeSpaceRevision, ResourceVersion int64
}

type spaceGrant struct{ principal, id string }

// Grants have both a reservation and an audit. Normalize UUIDs before
// deduplicating, and reject reservations that disagree with their summary.
func principalGrants(tenant, control, channel string, subjects []string, rows []sqlc.PrincipalSpaceGrantsRow) ([]spaceGrant, error) {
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
		if json.Unmarshal(row.Summary, &summary) != nil || summary.Subject != row.Principal || strings.TrimSpace(summary.Subject) == "" || summary.Caller != channel {
			return nil, ErrInconsistent
		}
		grant := row.Reservation
		if grant == "" {
			if summary.Grant == nil {
				return nil, ErrInconsistent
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
			return nil, ErrInconsistent
		}
		grant = parsed.String()
		if owner, ok := seen[grant]; ok {
			if owner != summary.Subject {
				return nil, ErrInconsistent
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
		return nil, ErrInconsistent
	}
	return grants, nil
}

// Queue revokes previously issued grants. Callers must hold the space and
// authorization revision locks, preventing issuance between read and enqueue.
func Queue(ctx context.Context, q *sqlc.Queries, tenant string, space Space, channel string, subjects []string, reason string) error {
	if channel == "" || len(subjects) == 0 && !(channel == "interactive" && reason == "workspace_rbac_role_changed") {
		return ErrInconsistent
	}
	return queue(ctx, q, tenant, space, channel, subjects, reason, nil)
}

// QueueDisabledChannel revokes every principal in one external channel.
// The empty array selects every subject in the channel, including service keys.
func QueueDisabledChannel(ctx context.Context, q *sqlc.Queries, tenant string, space Space, channel string) error {
	switch channel {
	case "service", "agent", "workflow", "mcp":
		return queue(ctx, q, tenant, space, channel, []string{}, "external_access_revoked", nil)
	default:
		return ErrInconsistent
	}
}

// QueueVisibilityLoss revokes interactive grants outside the remaining
// owner and explicit member set when a workspace-wide space is narrowed.
func QueueVisibilityLoss(ctx context.Context, q *sqlc.Queries, tenant string, space Space, retained map[string]bool) error {
	if len(retained) == 0 {
		return ErrInconsistent
	}
	return queue(ctx, q, tenant, space, "interactive", []string{}, "visibility_narrowed", retained)
}

func queue(ctx context.Context, q *sqlc.Queries, tenant string, space Space, channel string, subjects []string, reason string, retained map[string]bool) error {
	rows, err := q.PrincipalSpaceGrants(ctx, sqlc.PrincipalSpaceGrantsParams{Tenant: tenant, Control: space.ID, Channel: channel, Subjects: subjects})
	if err != nil {
		return err
	}
	if retained != nil {
		rows = slices.DeleteFunc(rows, func(r sqlc.PrincipalSpaceGrantsRow) bool { return retained[r.Principal] })
	}
	grants, err := principalGrants(tenant, space.ID, channel, subjects, rows)
	if err != nil {
		return err
	}
	if len(grants) == 0 {
		return nil
	}
	if space.Remote == "" {
		return ErrInconsistent
	}
	last, err := q.ReserveSpaceRevokes(ctx, sqlc.ReserveSpaceRevokesParams{Tenant: tenant, Control: space.ID, Amount: int64(len(grants))})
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
	n, err := q.QueueSpaceRevokes(ctx, sqlc.QueueSpaceRevokesParams{Tenant: tenant, Control: space.ID, Commands: payload,
		Version: space.ResourceVersion, Revision: space.KnowledgeSpaceRevision})
	if err != nil {
		return err
	}
	if n != int64(len(commands)) {
		return ErrInconsistent
	}
	return nil
}
