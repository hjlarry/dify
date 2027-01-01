package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// AppRun is for app-token detail and logs. Event subscriptions and stops
// always use the authenticated end user, never this application-wide lookup.
func (s Runs) AppRun(ctx context.Context, tenant, app, id string) (domain.Run, error) {
	if s.Pool == nil || uuid.Validate(id) != nil || uuid.Validate(tenant) != nil || uuid.Validate(app) != nil {
		return domain.Run{}, domain.ErrNoRun
	}
	row, err := sqlc.New(s.Pool).AppRunOwner(ctx, sqlc.AppRunOwnerParams{Tenant: tenant, App: app, RunID: id})
	if err != nil {
		return domain.Run{}, noRow(err, domain.ErrNoRun)
	}
	return s.Get(ctx, domain.Principal{Tenant: tenant, App: app, User: row.Actor, Role: row.ActorRole}, id)
}

func (s Runs) StreamState(ctx context.Context, p domain.Principal, id string, include, details bool) (domain.StreamState, error) {
	var state domain.StreamState
	if s.Pool == nil || !p.Valid() || uuid.Validate(id) != nil {
		return state, domain.ErrNoRun
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r, err := getRun(ctx, q, p, id)
		if err != nil {
			return err
		}
		state.Run = r
		if r.Terminal() {
			meta, err := q.ExecutionPosition(ctx, sqlc.ExecutionPositionParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.Role, RunID: id})
			if err != nil {
				return noRow(err, domain.ErrNoRun)
			}
			state.Creator = meta.Creator
			return nil
		}
		if r.Owner.Mode == "advanced-chat" && r.Owner.Conversation != "" {
			message, err := currentChat(ctx, q, p, id, include && r.Status != "paused")
			if err != nil {
				return err
			}
			state.Chat = &message
		}
		cursor, err := q.ExecutionCursor(ctx, sqlc.ExecutionCursorParams{Tenant: p.Tenant, App: p.App, RunID: id})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		state.Cursor = cursor.EventSeq
		if !include {
			return nil
		}
		nodes, err := q.ExecutionSnapshotNodes(ctx, sqlc.ExecutionSnapshotNodesParams{Tenant: p.Tenant, App: p.App, Workflow: r.Owner.Workflow, RunID: id})
		if err != nil {
			return err
		}
		byID := map[string]map[string]any{}
		if details && p.Role == "account" {
			rows, err := q.NodeExecutionDetails(ctx, sqlc.NodeExecutionDetailsParams{Tenant: p.Tenant, App: p.App, RunID: id})
			if err != nil {
				return err
			}
			for _, raw := range rows {
				var fields map[string]any
				dec := json.NewDecoder(bytes.NewReader(raw.Detail))
				dec.UseNumber()
				if err = dec.Decode(&fields); err != nil {
					return err
				}
				key, _ := fields["id"].(string)
				byID[key] = fields
			}
		}
		for _, row := range nodes {
			var path struct {
				Iteration string `json:"iteration_id"`
				Loop      string `json:"loop_id"`
			}
			_ = json.Unmarshal([]byte(row.Metadata), &path)
			node := domain.NodeRecord{ID: row.ID, Execution: row.Execution, Node: row.NodeID, Title: row.Title, Type: row.NodeType, Status: row.Status, Previous: row.Previous, Index: int(row.Index), Created: row.CreatedAt.Time, Finished: row.FinishedAt.Time}
			state.Nodes = append(state.Nodes, domain.SnapshotNode{NodeRecord: node, Details: byID[row.ID], Iteration: path.Iteration, Loop: path.Loop, Elapsed: row.ElapsedTime})
		}
		if r.Status != "paused" || cursor.PauseID == "" {
			return nil
		}
		reasons, err := q.LegacyPauseReasons(ctx, cursor.PauseID)
		if err != nil {
			return err
		}
		for _, reason := range reasons {
			if reason.Type == "external_wait" {
				row, err := q.ReadExternalWait(ctx, sqlc.ReadExternalWaitParams{WaitID: reason.FormID, Tenant: p.Tenant, App: p.App, RunID: id, Node: reason.NodeID})
				if err != nil {
					return err
				}
				wait := domain.ExternalWait{ID: reason.FormID, Node: reason.NodeID, Execution: row.Execution, Frame: row.FrameID}
				for _, n := range state.Nodes {
					if n.Execution == row.Execution && n.Node == reason.NodeID {
						wait.Title = n.Title
						break
					}
				}
				state.Waits = append(state.Waits, wait)
				continue
			}
			if reason.Type != "hitl_required" && reason.Type != "human_input_required" {
				continue
			}
			f, err := executionForm(ctx, q, r.Owner, reason.FormID, reason.NodeID)
			if err != nil {
				return err
			}
			if f.Status == "waiting" {
				state.Forms = append(state.Forms, domain.PendingForm{Record: f})
			}
		}
		return nil
	})
	if err != nil {
		return domain.StreamState{}, err
	}
	return state, nil
}

func (s Runs) IsDraft(ctx context.Context, p domain.Principal, id string) (bool, error) {
	if !p.Valid() || uuid.Validate(id) != nil {
		return false, domain.ErrNoWorkflow
	}
	return sqlc.New(s.Pool).IsDraftExecution(ctx, sqlc.IsDraftExecutionParams{Tenant: p.Tenant, App: p.App, Workflow: id})
}

func (s Runs) AccountRun(ctx context.Context, tenant, actor, id string) (domain.Principal, error) {
	p := domain.Principal{Tenant: tenant, User: actor, Role: "account"}
	if s.Pool == nil || uuid.Validate(tenant) != nil || uuid.Validate(actor) != nil || uuid.Validate(id) != nil {
		return p, domain.ErrNoRun
	}
	app, err := sqlc.New(s.Pool).AccountRunApp(ctx, sqlc.AccountRunAppParams{Tenant: tenant, Actor: actor, RunID: id})
	p.App = app
	return p, noRow(err, domain.ErrNoRun)
}
