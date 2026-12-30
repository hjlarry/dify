package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) GuestChoices(ctx context.Context, g connection.Guest, conversation string) (connection.Choices, error) {
	out := connection.Choices{}
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, current string) error {
		if conversation != "" {
			if _, err := guestPublication(ctx, q, g, current, "", conversation); err != nil {
				return err
			}
		}
		rows, err := q.GuestChoices(ctx, sqlc.GuestChoicesParams{Tenant: g.Tenant, App: g.App, Visitor: g.User, Conversation: conversation})
		if err != nil {
			return err
		}
		for _, r := range rows {
			out[r.NodeID] = r.ConnectionID
		}
		return nil
	})
	return out, err
}

// Load public data and revision guards in one query. The credential blob
// is fetched separately only when a provider check or execution needs it.
func (s *Store) GuestRecords(ctx context.Context, g connection.Guest, ids []string) (map[string]connection.Record, error) {
	out := map[string]connection.Record{}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		rows, err := q.GuestConnectionDetails(ctx, sqlc.GuestConnectionDetailsParams{Tenant: g.Tenant, Visitor: g.User, Ids: ids})
		if err != nil {
			return err
		}
		for _, r := range rows {
			row := guestRecord(sqlc.EndUserConnection(r))
			out[row.Info.ID] = row
		}
		return nil
	})
	return out, err
}

func (s *Store) GuestApprovals(ctx context.Context, g connection.Guest) ([]connection.Contract, error) {
	var out []connection.Contract
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		rows, err := q.GuestApprovedContracts(ctx, sqlc.GuestApprovedContractsParams{Tenant: g.Tenant, App: g.App, Visitor: g.User})
		if err != nil {
			return err
		}
		for _, r := range rows {
			c, e := readContract(sqlc.ReadConnectionRevisionRow(r), g.Tenant, g.App)
			if e != nil {
				return e
			}
			out = append(out, c)
		}
		return nil
	})
	return out, err
}

func verifyChoiceContract(ctx context.Context, q *sqlc.Queries, g connection.Guest, pub domain.GuestPublication, revision string) (map[string]string, error) {
	r, err := q.ReadConnectionRevision(ctx, sqlc.ReadConnectionRevisionParams{Tenant: g.Tenant, App: g.App, Revision: revision})
	if err != nil {
		return nil, missing(err, connection.ErrRevisionChanged)
	}
	accepted, err := readContract(r, g.Tenant, g.App)
	if err != nil {
		return nil, err
	}
	reqs, err := pub.Graph.ConnectionRequirements()
	if err != nil {
		return nil, err
	}
	current := connection.ContractFor(g.Tenant, g.App, reqs)
	for i, p := range current.Providers {
		saved, ok := accepted.Provider(p.Name)
		if !ok {
			return nil, connection.ErrRevisionChanged
		}
		current.Providers[i].Artifact = saved.Artifact
		id, err := provider.ToolID(p.Name)
		if err != nil {
			return nil, connection.ErrConfiguration
		}
		for j, client := range p.Clients {
			p.Clients[j], err = lockedOAuthClient(ctx, q, g.Tenant, id, client.Source)
			if err != nil {
				return nil, err
			}
		}
	}
	canonical, err := current.Canonical()
	if err != nil || canonical != r.Snapshot {
		return nil, connection.ErrRevisionChanged
	}
	nodes := map[string]string{}
	for _, req := range reqs {
		nodes[req.Node] = req.Provider
	}
	return nodes, nil
}

func lockGuestChoices(ctx context.Context, q *sqlc.Queries, g connection.Guest, pub domain.GuestPublication, in connection.Selection) error {
	nodes, err := verifyChoiceContract(ctx, q, g, pub, in.Approval.Revision)
	if err != nil {
		return err
	}
	for _, choice := range in.Chosen {
		if nodes[choice.Node] != choice.Provider || choice.Provider == "" {
			return connection.ErrConflict
		}
		_, err = q.LockGuestChoice(ctx, sqlc.LockGuestChoiceParams{Tenant: g.Tenant, Visitor: g.User, Connection: choice.Guard.ID, Expected: choice.Guard.Revision, Provider: choice.Provider})
		if err != nil {
			return missing(err, connection.ErrConflict)
		}
	}
	return nil
}

// A preflight grants consent even when a credential needs reconnecting.
// It must never overwrite the visitor's saved app or conversation choices.
func (s *Store) CompleteGuestPreflight(ctx context.Context, g connection.Guest, in connection.Selection) error {
	if in.Approval.Revision == "" {
		_, err := s.GuestPublication(ctx, g, in.Workflow, in.Conversation)
		return err
	}
	return s.mutateGuest(ctx, g, func(q *sqlc.Queries, current string) error {
		pub, err := guestPublication(ctx, q, g, current, in.Workflow, in.Conversation)
		if err != nil {
			return err
		}
		if err = lockGuestChoices(ctx, q, g, pub, in); err != nil {
			return err
		}
		return recordApproval(ctx, q, g, in.Approval)
	})
}

// The app defaults and the targeted conversation are replaced together.
// Omissions clear previous choices. An empty conversation must stay empty.
func (s *Store) ReplaceGuestChoices(ctx context.Context, g connection.Guest, in connection.Selection) error {
	return s.mutateGuest(ctx, g, func(q *sqlc.Queries, current string) error {
		pub, err := guestPublication(ctx, q, g, current, in.Workflow, in.Conversation)
		if err != nil {
			return err
		}
		if in.Conversation != "" {
			_, err = q.LockGuestConversation(ctx, sqlc.LockGuestConversationParams{App: g.App, Visitor: g.User, Conversation: in.Conversation})
			if err != nil {
				return missing(err, connection.ErrConversation)
			}
		}
		if err = lockGuestChoices(ctx, q, g, pub, in); err != nil {
			return err
		}
		if err = q.ClearGuestDefaults(ctx, sqlc.ClearGuestDefaultsParams{Tenant: g.Tenant, App: g.App, Visitor: g.User}); err != nil {
			return err
		}
		if in.Conversation != "" {
			if err = q.ClearGuestConversationChoices(ctx, sqlc.ClearGuestConversationChoicesParams{Tenant: g.Tenant, App: g.App, Conversation: in.Conversation}); err != nil {
				return err
			}
		}
		for _, choice := range in.Chosen {
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			if err = q.AddGuestDefault(ctx, sqlc.AddGuestDefaultParams{ID: id.String(), Tenant: g.Tenant, App: g.App, Workflow: pub.Workflow, Visitor: g.User, Node: choice.Node, Connection: choice.Guard.ID, Provider: choice.Provider}); err != nil {
				return err
			}
			if in.Conversation != "" {
				sessionID, err := uuid.NewV7()
				if err != nil {
					return err
				}
				if err = q.AddGuestConversationChoice(ctx, sqlc.AddGuestConversationChoiceParams{ID: sessionID.String(), Tenant: g.Tenant, App: g.App, Workflow: pub.Workflow, Conversation: in.Conversation, Node: choice.Node, Connection: choice.Guard.ID, Provider: choice.Provider}); err != nil {
					return err
				}
			}
		}
		return recordApproval(ctx, q, g, in.Approval)
	})
}
