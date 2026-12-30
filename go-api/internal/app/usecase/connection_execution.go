package usecase

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

// PrepareGuestRun accepts only the workflow selected by the backend. The
// conversation is empty until the first Chatflow turn has been admitted.
func (s *Service) PrepareGuestRun(ctx context.Context, g connection.Guest, workflow, conversation string, personal bool, raw connection.RunInput) (*connection.Execution, error) {
	in, err := raw.Selection(conversation)
	if err != nil {
		return nil, err
	}
	if !personal {
		if in.Revision != "" {
			_, _, live, err := s.approvedGraph(ctx, g, workflow, conversation, in.Revision)
			if err != nil {
				return nil, err
			}
			if len(live.Requirements) != 0 {
				return nil, connection.ErrRevisionChanged
			}
		}
		if len(in.Choices) > 0 {
			return nil, connection.ErrConfiguration
		}
		return nil, nil
	}
	if in.Revision == "" {
		return nil, connection.ErrConfiguration
	}
	if conversation != "" && raw.Connections == nil {
		saved, err := s.Apps.GuestChoices(ctx, g, conversation)
		if err != nil {
			return nil, err
		}
		if len(saved) != 0 {
			refresh, err := s.reauthorizationRequired(ctx, g, workflow)
			if err != nil {
				return nil, err
			}
			if refresh {
				return nil, connection.ErrRevisionChanged
			}
		}
		in.Choices = saved
	}
	view, err := s.GuestPreflight(ctx, g, workflow, in)
	if err != nil {
		return nil, err
	}
	return view.Execution(g, in.Choices)
}

func executionBinding(e connection.Execution, pub domain.PublishedGraph, live webContract, node, name string) (connection.Requirement, string, error) {
	var req connection.Requirement
	for _, r := range live.Requirements {
		if slices.Contains(r.Nodes, node) {
			req = r
			break
		}
	}
	actual := ""
	for _, n := range pub.Nodes {
		if n.ID == node && n.Type != "custom-note" {
			actual, _ = n.Data["tool_name"].(string)
			break
		}
	}
	if req.Node == "" || actual != name || name == "" {
		return req, "", connection.ErrConfiguration
	}
	var id string
	for _, b := range e.Selections {
		if b.Node == req.Node && b.Provider == req.Provider {
			id = b.ID
			break
		}
	}
	if id == "" {
		return req, "", connection.ErrRequired
	}
	return req, id, nil
}

func (s *Service) runtimeChoice(ctx context.Context, e connection.Execution, live webContract, req connection.Requirement, id string) (choiceTargets, error) {
	row, err := s.Apps.PersonalConnection(ctx, e.Guest, id)
	if err != nil {
		return choiceTargets{}, err
	}
	targets, err := s.bindChoices(ctx, e.Guest, e.Workflow, live, map[string]connection.Record{id: row}, connection.Choices{req.Node: id})
	if err != nil {
		return targets, err
	}
	return targets, targets.applicable(req, id)
}

// ResolveGuestTool binds a concrete node against the run's immutable graph.
// A later publication must never change the tool or provider of a paused run.
func (s *Service) ResolveGuestTool(ctx context.Context, e connection.Execution, graph, node, name string) (provider.ToolRequest, func(context.Context) error, error) {
	var empty provider.ToolRequest
	if !e.ValidFor(e.Guest, e.Workflow) {
		return empty, nil, connection.ErrIdentity
	}
	if !s.Auth.Config.AnonymousEndUserAuth {
		return empty, nil, connection.ErrLogin
	}
	var pub domain.PublishedGraph
	if json.Unmarshal([]byte(graph), &pub) != nil {
		return empty, nil, connection.ErrConfiguration
	}
	_, live, err := s.approvedContract(ctx, e.Guest, e.Revision, pub)
	if err != nil {
		return empty, nil, err
	}
	req, id, err := executionBinding(e, pub, live, node, name)
	if err != nil {
		return empty, nil, err
	}
	before, err := s.runtimeChoice(ctx, e, live, req, id)
	if err != nil {
		return empty, nil, err
	}
	switch before.records[id].Info.Status {
	case "invalid":
		return empty, nil, connection.ErrCredentials
	case "reconnect_required":
		return empty, nil, connection.ErrReconnect
	}
	snapshot, err := s.checkConnection(ctx, e.Guest, id, live.Contract)
	if err != nil {
		return empty, nil, err
	}
	_, latest, err := s.approvedContract(ctx, e.Guest, e.Revision, pub)
	if err != nil {
		return empty, nil, err
	}
	after, err := s.runtimeChoice(ctx, e, latest, req, id)
	if err != nil {
		return empty, nil, err
	}
	row := after.records[id]
	if row.Revision != snapshot.revision || !reflect.DeepEqual(before.clients, after.clients) || live.plugins[req.Provider].Identifier != latest.plugins[req.Provider].Identifier {
		return empty, nil, connection.ErrConflict
	}
	status := after.preflightStatus(req, id, snapshot)
	if err = status.Require(id); err != nil {
		return empty, nil, err
	}
	plugin := latest.plugins[req.Provider]
	declaration, err := plugin.Tool(name)
	if err != nil {
		return empty, nil, connection.ErrConfiguration
	}
	values, err := s.openConnection(ctx, e.Tenant, row.Sealed)
	if err != nil {
		return empty, nil, err
	}
	guard := row.Guard()
	change := connection.Change{Approval: connection.Approval(e.Revision, latest.revision)}
	if _, err = s.Apps.UpdatePersonalConnection(ctx, e.Guest, guard, change); err != nil {
		return empty, nil, err
	}
	dispatch := provider.Dispatch{Tenant: e.Tenant, App: e.App, User: e.User, ID: plugin.ID, Identifier: plugin.Identifier, Credentials: values, CredentialType: row.Info.Kind}
	use := func(ctx context.Context) error {
		if !s.Auth.Config.AnonymousEndUserAuth {
			return connection.ErrLogin
		}
		return s.Apps.RecordGuestUse(ctx, e.Guest, guard)
	}
	return provider.ToolRequest{Dispatch: dispatch, Tool: name, Declaration: declaration}, use, nil
}
