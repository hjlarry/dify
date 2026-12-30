package repo

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Plugin callers may supply a session identifier. Resolve it once before
// signing, then require that exact persisted actor at the data endpoint.
func (s Store) FileOwner(ctx context.Context, o domain.FileOwner, provision bool) (domain.FileOwner, error) {
	if uuid.Validate(o.Tenant) != nil {
		return o, domain.ErrFileTenant
	}
	if o.Conversation != "" && uuid.Validate(o.Conversation) != nil {
		return o, domain.ErrFileUser
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		exists, err := q.AgentFileTenant(ctx, o.Tenant)
		if err != nil {
			return err
		}
		if !exists {
			return domain.ErrFileTenant
		}
		if o.ActorRole() == "end-user" && provision {
			session := o.User
			if session == "" {
				session = "DEFAULT-USER"
			}
			if utf8.RuneCountInString(session) > 255 || strings.ContainsRune(session, 0) {
				return domain.ErrFileUser
			}
			if err = q.LockEndUser(ctx, "agent:"+o.Tenant+":"+session); err != nil {
				return err
			}
			var knownID string
			if id, parseErr := uuid.Parse(session); parseErr == nil {
				knownID = id.String()
			}
			o.User, err = q.AgentEndUser(ctx, sqlc.AgentEndUserParams{Tenant: o.Tenant, KnownID: knownID, Session: session})
			if errors.Is(err, pgx.ErrNoRows) && o.Conversation == "" {
				o.User, err = q.NewAgentEndUser(ctx, sqlc.NewAgentEndUserParams{Tenant: o.Tenant, Session: session, Anonymous: session == "DEFAULT-USER"})
			}
			if err != nil {
				return noRow(err, domain.ErrFileUser)
			}
		}
		if uuid.Validate(o.User) != nil {
			return domain.ErrFileUser
		}
		ok, err := q.AgentFileOwner(ctx, sqlc.AgentFileOwnerParams{Tenant: o.Tenant, ActorRole: o.ActorRole(), Actor: o.User, Conversation: o.Conversation})
		if err != nil {
			return err
		}
		if !ok {
			return domain.ErrFileUser
		}
		return nil
	})
	return o, err
}

func (s Store) SaveGrantedFile(ctx context.Context, o domain.FileOwner, f knowledge.Upload) error {
	if f.Tenant != o.Tenant || f.Actor != o.User || f.Conversation != o.Conversation || f.Size < 0 || f.Size > 1<<31-1 {
		return domain.ErrFileGrant
	}
	n, err := sqlc.New(s.Pool).InsertGrantedToolFile(ctx, sqlc.InsertGrantedToolFileParams{FileID: f.ID, Actor: o.User, ActorRole: o.ActorRole(), Tenant: o.Tenant, Conversation: o.Conversation, ObjectKey: f.Key, Media: f.Media, Filename: f.Name, Size: int32(f.Size)})
	if err == nil && n != 1 {
		return domain.ErrFileGrant
	}
	return err
}
