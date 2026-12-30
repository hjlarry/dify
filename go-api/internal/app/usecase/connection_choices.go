package usecase

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

func (s *Service) reauthorizationRequired(ctx context.Context, g connection.Guest, workflow string) (bool, error) {
	pub, err := s.Apps.GuestPublication(ctx, g, workflow, "")
	if errors.Is(err, connection.ErrRevisionChanged) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	live, err := s.resolveContract(ctx, g.Tenant, g.App, &pub.Graph)
	if err != nil || len(live.Requirements) == 0 {
		return false, err
	}
	approved, err := s.Apps.GuestApprovals(ctx, g)
	if err != nil {
		return false, err
	}
	for _, c := range approved {
		if s.compatibleContract(ctx, live.Contract, c) {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) choiceView(ctx context.Context, g connection.Guest, choices connection.Choices, reauthorize bool) (connection.Configuration, error) {
	out := connection.Configuration{Connections: map[string]*connection.Summary{}, Reauthorize: reauthorize}
	rows, err := s.Apps.GuestRecords(ctx, g, choices.IDs())
	if err != nil {
		return out, err
	}
	for node, id := range choices {
		if id == "" {
			continue
		}
		if row, ok := rows[id]; ok {
			out.Connections[node] = &row.Info
		} else {
			out.Connections[node] = nil
		}
	}
	return out, nil
}

func (s *Service) GuestConfiguration(ctx context.Context, g connection.Guest, conversation string) (connection.Configuration, error) {
	var empty connection.Configuration
	choices, err := s.Apps.GuestChoices(ctx, g, conversation)
	if err != nil {
		return empty, err
	}
	reauth, err := s.reauthorizationRequired(ctx, g, "")
	if err != nil {
		return empty, err
	}
	return s.choiceView(ctx, g, choices, reauth)
}

type choiceTargets struct {
	live     webContract
	workflow string
	clients  map[string]connection.ClientRef
	records  map[string]connection.Record
}

// Only open an OAuth client when an actual OAuth connection was supplied
// for the provider. Listing API keys must not need a working OAuth client.
func (s *Service) resolveChoices(ctx context.Context, g connection.Guest, workflow string, in connection.SelectionInput) (choiceTargets, error) {
	var out choiceTargets
	ids := in.Choices.IDs()
	if len(ids) > 0 && !s.Auth.Config.AnonymousEndUserAuth {
		return out, connection.ErrLogin
	}
	records, err := s.Apps.GuestRecords(ctx, g, ids)
	if err != nil {
		return out, err
	}
	pub, _, live, err := s.approvedGraph(ctx, g, workflow, in.Conversation, in.Revision)
	if err != nil {
		return out, err
	}
	return s.bindChoices(ctx, g, pub.Workflow, live, records, in.Choices)
}

func (s *Service) bindChoices(ctx context.Context, g connection.Guest, workflow string, live webContract, records map[string]connection.Record, choices connection.Choices) (choiceTargets, error) {
	var out choiceTargets
	if len(live.Requirements) > 0 && !s.Auth.Config.AnonymousEndUserAuth {
		return out, connection.ErrLogin
	}
	out = choiceTargets{workflow: workflow, live: live, clients: map[string]connection.ClientRef{}, records: records}
	oauth := map[string]bool{}
	for _, row := range records {
		if row.Info.Kind == "oauth2" {
			oauth[row.Info.Provider] = true
		}
	}
	type clientKey struct{ provider, source string }
	clients := map[clientKey]connection.ClientRef{}
	known := map[string]bool{}
	for _, r := range live.Requirements {
		known[r.Node] = true
		if err := requireTool(live.plugins[r.Provider], r); err != nil {
			return out, err
		}
		source := r.OAuthSource()
		if !oauth[r.Provider] || source == "" {
			continue
		}
		key := clientKey{r.Provider, source}
		ref, ok := clients[key]
		if !ok {
			c, err := s.personalClient(ctx, g.Tenant, r.Provider, source, nil)
			if err != nil && !errors.Is(err, connection.ErrReconnect) {
				return out, err
			}
			if err == nil {
				approved, _ := live.Provider(r.Provider)
				if !c.ref.In(approved) {
					return out, connection.ErrRevisionChanged
				}
				ref = c.ref
			}
			clients[key] = ref
		}
		out.clients[r.Node] = ref
	}
	for node := range choices {
		if !known[node] {
			return out, connection.ErrConfiguration
		}
	}
	return out, nil
}

func (t choiceTargets) applicable(r connection.Requirement, id string) error {
	row, ok := t.records[id]
	if !ok {
		return connection.ErrNotFound
	}
	if row.Info.Provider != r.Provider || !slices.Contains(r.Methods, row.Info.Kind) {
		return connection.ErrConfiguration
	}
	if row.Info.Kind == "oauth2" && !row.ClientRef.SameCredentials(t.clients[r.Node]) {
		return connection.ErrReconnect
	}
	return nil
}

func (s *Service) SaveGuestConfiguration(ctx context.Context, g connection.Guest, in connection.SelectionInput) (connection.Configuration, error) {
	var empty connection.Configuration
	targets, err := s.resolveChoices(ctx, g, "", in)
	if err != nil {
		return empty, err
	}
	selection := connection.Selection{Workflow: targets.workflow, Conversation: in.Conversation, Approval: connection.Approval(in.Revision, targets.live.revision)}
	for _, r := range targets.live.Requirements {
		id := in.Choices[r.Node]
		if id == "" {
			continue
		}
		if err = targets.applicable(r, id); err != nil {
			return empty, err
		}
		selection.Chosen = append(selection.Chosen, connection.Choice{Node: r.Node, Provider: r.Provider, Guard: targets.records[id].Guard()})
	}
	after, err := s.resolveChoices(ctx, g, targets.workflow, in)
	if err != nil {
		return empty, err
	}
	if after.live.revision != targets.live.revision || !reflect.DeepEqual(after.clients, targets.clients) {
		return empty, connection.ErrConflict
	}
	if err := s.Apps.ReplaceGuestChoices(ctx, g, selection); err != nil {
		return empty, err
	}
	return s.choiceView(ctx, g, in.Choices, false)
}
