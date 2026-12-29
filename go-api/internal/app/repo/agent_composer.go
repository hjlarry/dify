package repo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type composerState struct {
	head   sqlc.AgentComposerHeadRow
	draft  sqlc.EditorDraftRow
	config domain.AgentComposer
}

// A read falls back to the active snapshot without creating or rebasing
// anything. All three projections are read under the parent Agent lock.
func (e agentEditor) composer(ctx context.Context) (composerState, error) {
	var state composerState
	var err error
	state.head, err = e.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent})
	if err != nil {
		return state, missing(err, domain.ErrAgentMissing)
	}
	state.draft, err = e.draft(ctx, "")
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return state, err
	}
	raw := state.draft.ConfigSnapshot
	if state.draft.ID == "" || e.active.Scope == "workflow_only" && e.active.VersionID != "" && state.draft.Base != e.active.VersionID {
		raw = e.active.Config
	}
	if raw == "" {
		return state, domain.ErrAgentVersion
	}
	state.config, err = domain.StoredComposer(raw)
	return state, err
}

func (s composerState) response(save bool, op *domain.CandidateOperation) (domain.View, error) {
	var agent domain.View
	if err := json.Unmarshal([]byte(s.head.IdentityDoc), &agent); err != nil {
		return nil, err
	}
	doc := domain.View{"variant": "agent_app", "agent": agent, "agent_soul": s.config.Soul,
		"active_config_snapshot": json.RawMessage(s.head.VersionDoc), "active_config_is_published": s.head.Published,
		"config_revision": s.head.Revision, "draft": json.RawMessage(nil), "candidate_operation": op, "invalid_call_agent_ids": s.config.InvalidCalls(),
		"save_options": []string{"save_to_current_version"}, "validation": nil,
		"app_id": agent["app_id"], "backing_app_id": agent["backing_app_id"], "hidden_app_backed": agent["hidden_app_backed"],
		"chat_endpoint": "/console/api/agent/" + agent["id"].(string) + "/chat-messages"}
	if s.draft.ID != "" {
		doc["draft"] = json.RawMessage(s.draft.Summary)
	}
	if save {
		doc["validation"] = s.config.Findings()
	}
	return doc, nil
}

func (s *Store) AgentComposer(ctx context.Context, sc domain.Scope) (domain.View, error) {
	var out domain.View
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		current, err := e.composer(ctx)
		if err != nil {
			return err
		}
		out, err = current.response(false, nil)
		return err
	})
	return out, err
}

func advanceComposer(ctx context.Context, q *sqlc.Queries, tenant, scope string, managed bool) (string, error) {
	rev, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return rev.String(), q.AdvanceComposerRevision(ctx, sqlc.AdvanceComposerRevisionParams{Tenant: tenant, Scope: scope, Revision: rev.String(), Managed: managed})
}

func checkCallTargets(ctx context.Context, q *sqlc.Queries, sc domain.Scope, ids []string, visible domain.Filter) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if id == sc.Agent || !visible.Unrestricted && !slices.Contains(visible.Permitted, id) {
			return domain.ErrCallTarget
		}
	}
	got, err := q.ComposerCallTargets(ctx, sqlc.ComposerCallTargetsParams{Tenant: sc.Tenant, Targets: ids})
	if err != nil {
		return err
	}
	if len(got) != len(ids) {
		return domain.ErrCallTarget
	}
	return nil
}

// The operation is scoped to tenant, object and account. Reusing the key
// with any other target or read revision is a conflict.
func readReceipt(ctx context.Context, q *sqlc.Queries, sc domain.Scope, scope, expected string, op *domain.CandidateOperation) (bool, error) {
	if op == nil {
		return false, nil
	}
	row, err := q.ComposerCandidateReceipt(ctx, sqlc.ComposerCandidateReceiptParams{Tenant: sc.Tenant, Scope: scope, Account: sc.Account, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(op.Key)))})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.Target != op.Target || row.CandidateKind != op.Kind || row.ExpectedRevision != expected {
		return false, domain.ErrAgentChanged
	}
	op.Applied, op.Revision = row.Applied, row.Revision
	return true, nil
}

func writeReceipt(ctx context.Context, q *sqlc.Queries, sc domain.Scope, scope, expected, revision string, op *domain.CandidateOperation) error {
	if op == nil {
		return nil
	}
	op.Revision = revision
	return q.SaveComposerReceipt(ctx, sqlc.SaveComposerReceiptParams{Tenant: sc.Tenant, Scope: scope, Account: sc.Account, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(op.Key))), Target: op.Target, Expected: expected, Revision: revision, Applied: op.Applied})
}

func (s *Store) SaveComposer(ctx context.Context, sc domain.Scope, c domain.AgentComposer, visible domain.Filter) (domain.View, error) {
	op, err := c.Operation()
	if err != nil {
		return nil, err
	}
	if op != nil && !visible.Unrestricted && !slices.Contains(visible.Permitted, op.Target) {
		return nil, domain.ErrCallTarget
	}
	var out domain.View
	scope := "agent:" + sc.Agent
	err = s.editAgent(ctx, sc, func(e agentEditor) error {
		current, err := e.composer(ctx)
		if err != nil {
			return err
		}
		replay, err := readReceipt(ctx, e.q, sc, scope, c.Expected(), op)
		if err != nil {
			return err
		}
		if replay {
			out, err = current.response(true, op)
			return err
		}
		if op == nil {
			if err = e.checkResources(ctx, c); err != nil {
				return err
			}
		}
		change, err := c.SharedChange(current.config, op)
		if err != nil {
			return err
		}
		if err = c.CheckRevision(current.head.Revision, current.head.Managed, change.Managed); err != nil {
			return err
		}
		if err = checkCallTargets(ctx, e.q, sc, change.Targets, visible); err != nil {
			return err
		}
		prev, err := e.ensureDraft(ctx, "")
		if err != nil {
			return err
		}
		next := prev
		next.ConfigSnapshot = change.Config
		if next.Base == "" {
			next.Base = e.active.VersionID
		}
		next, err = e.save(ctx, "", sc.Account, prev, next)
		if err != nil {
			return err
		}
		nextConfig, err := domain.StoredComposer(next.ConfigSnapshot)
		if err != nil {
			return err
		}
		matches := next.Home == e.active.Home && nextConfig.SameConfig(e.active.Config)
		if err = e.q.SetAgentDraftState(ctx, sqlc.SetAgentDraftStateParams{Tenant: sc.Tenant, Agent: sc.Agent, Account: sc.Account, Matches: matches}); err != nil {
			return err
		}
		rev, err := advanceComposer(ctx, e.q, sc.Tenant, scope, change.Managed)
		if err != nil {
			return err
		}
		if err = writeReceipt(ctx, e.q, sc, scope, c.Expected(), rev, op); err != nil {
			return err
		}
		current.head, err = e.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: sc.Tenant, Agent: sc.Agent})
		if err != nil {
			return err
		}
		current.draft, current.config = next, nextConfig
		out, err = current.response(true, op)
		return err
	})
	return out, err
}

func checkComposerApps(ctx context.Context, q *sqlc.Queries, tenant string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	apps, err := q.EditorToolApps(ctx, sqlc.EditorToolAppsParams{Tenant: tenant, Apps: ids})
	if err != nil {
		return err
	}
	if len(apps) != len(ids) {
		return domain.ErrToolApplication
	}
	return nil
}

func (s *Store) CheckComposerApps(ctx context.Context, tenant string, ids []string) error {
	return checkComposerApps(ctx, sqlc.New(s.Pool), tenant, ids)
}
func (s *Store) ComposerDatasets(ctx context.Context, tenant string, ids []string) (map[string]domain.View, error) {
	labels := map[string]domain.View{}
	valid := []string{}
	for _, v := range ids {
		if id, err := uuid.Parse(v); err == nil {
			valid = append(valid, id.String())
		}
	}
	if len(valid) == 0 {
		return labels, nil
	}
	rows, err := sqlc.New(s.Pool).ComposerDatasets(ctx, sqlc.ComposerDatasetsParams{Tenant: tenant, Ids: valid})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		labels[r.ID] = domain.View{"name": r.Name, "description": r.Description}
	}
	return labels, nil
}
