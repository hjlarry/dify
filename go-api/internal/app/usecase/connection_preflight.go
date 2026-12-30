package usecase

import (
	"context"
	"errors"
	"reflect"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

func (s *Service) checkSelected(ctx context.Context, g connection.Guest, targets choiceTargets, choices connection.Choices) (map[string]checkSnapshot, error) {
	snapshots := map[string]checkSnapshot{}
	for _, r := range targets.live.Requirements {
		id := choices[r.Node]
		row, ok := targets.records[id]
		if !ok {
			continue
		}
		if err := targets.applicable(r, id); err != nil {
			if errors.Is(err, connection.ErrReconnect) {
				continue
			}
			return nil, err
		}
		if _, seen := snapshots[id]; seen {
			continue
		}
		snap, err := s.checkConnection(ctx, g, id, targets.live.Contract)
		switch {
		case errors.Is(err, connection.ErrNotFound):
			return nil, connection.ErrConflict
		case errors.Is(err, connection.ErrCheckUnavailable):
			snap = checkSnapshot{revision: row.Revision}
		case err != nil:
			return nil, err
		}
		snapshots[id] = snap
	}
	return snapshots, nil
}

func (targets choiceTargets) preflightStatus(r connection.Requirement, id string, snap checkSnapshot) connection.PreflightStatus {
	state := "disconnected"
	out := connection.PreflightStatus{Node: r.Node, Provider: r.Provider, State: &state}
	row, ok := targets.records[id]
	if !ok {
		return out
	}
	out.ID = &id
	if snap.check.Status != "" {
		out.Check = &snap.check
	}
	switch {
	case errors.Is(targets.applicable(r, id), connection.ErrReconnect):
		state = "reconnect_required"
	case row.Info.Status == "invalid" || snap.check.Status == "invalid":
		state = "invalid"
	case row.Info.Status == "reconnect_required":
		state = "reconnect_required"
	case out.Check == nil || out.Check.Status == "temporarily_unavailable":
		out.State = nil
		if out.Check == nil {
			fallback := unavailableCheck()
			out.Check = &fallback
		}
	default:
		state = "connected"
	}
	return out
}

func (s *Service) GuestPreflight(ctx context.Context, g connection.Guest, workflow string, in connection.SelectionInput) (connection.Preflight, error) {
	var empty connection.Preflight
	targets, err := s.resolveChoices(ctx, g, workflow, in)
	if err != nil {
		return empty, err
	}
	checked, err := s.checkSelected(ctx, g, targets, in.Choices)
	if err != nil {
		return empty, err
	}
	latest, err := s.resolveChoices(ctx, g, targets.workflow, in)
	if err != nil {
		return empty, err
	}
	if !reflect.DeepEqual(latest.live.Requirements, targets.live.Requirements) || !reflect.DeepEqual(latest.clients, targets.clients) {
		return empty, connection.ErrConflict
	}
	// Only IDs visible to this guest at the start may become visible at the end.
	for id, row := range targets.records {
		expected := row.Revision
		if snapshot, ok := checked[id]; ok {
			expected = snapshot.revision
		}
		current, ok := latest.records[id]
		if !ok || current.Revision != expected {
			return empty, connection.ErrConflict
		}
		targets.records[id] = current
	}
	out := connection.Preflight{Workflow: latest.workflow, Revision: latest.live.revision, Ready: true, Connections: []connection.PreflightStatus{}}
	selection := connection.Selection{Workflow: out.Workflow, Conversation: in.Conversation}
	if len(latest.live.Requirements) > 0 {
		selection.Approval = connection.Approval(in.Revision, out.Revision)
	}
	for _, r := range latest.live.Requirements {
		id := in.Choices[r.Node]
		view := targets.preflightStatus(r, id, checked[id])
		if view.State == nil || *view.State != "connected" {
			out.Ready = false
		}
		if view.ID != nil {
			selection.Chosen = append(selection.Chosen, connection.Choice{Node: r.Node, Provider: r.Provider, Guard: targets.records[id].Guard()})
		}
		out.Connections = append(out.Connections, view)
	}
	if err = s.Apps.CompleteGuestPreflight(ctx, g, selection); err != nil {
		return empty, err
	}
	return out, nil
}
