package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) IssueFormUpload(ctx context.Context, f domain.FormRecord, r domain.Recipient, grant string) error {
	n, err := sqlc.New(s.Pool).IssueFormUpload(ctx, sqlc.IssueFormUploadParams{ID: uuid.NewString(), GrantToken: grant, Tenant: f.Tenant, App: f.App, FormID: f.ID, Recipient: r.ID, Link: r.Token})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrNoForm
	}
	return nil
}

func resolveGrant(ctx context.Context, q *sqlc.Queries, token string, global time.Duration) (files.FormUpload, error) {
	g, err := q.ResolveFormUpload(ctx, token)
	if err != nil {
		return files.FormUpload{}, noRow(err, files.ErrFormUpload)
	}
	f := domain.FormRecord{ID: g.FormID, Created: g.CreatedAt.Time, Expires: g.ExpirationTime.Time, Status: g.Status}
	if e := f.Active(time.Now(), global); e != nil {
		if e == domain.ErrFormSubmitted {
			return files.FormUpload{}, identity.Reject(412, "human_input_form_submitted", fmt.Sprintf("This form has already been submitted by another user, form_id=%s", f.ID))
		}
		return files.FormUpload{}, identity.Reject(412, "human_input_form_expired", "This form has expired, form_id="+f.ID)
	}
	return files.FormUpload{ID: g.GrantID, Form: g.FormID, Recipient: g.Recipient, Tenant: g.Tenant, App: g.App, Role: g.ActorRole, User: g.Actor}, nil
}
func (s Runs) ResolveFormUpload(ctx context.Context, token string, global time.Duration) (files.FormUpload, error) {
	return resolveGrant(ctx, sqlc.New(s.Pool), token, global)
}

// Recheck under a share lock after the object write. A closing form and a
// concurrent attachment must serialize before the grant can be published.
func (s Runs) AttachFormFile(ctx context.Context, token string, g files.FormUpload, id string, global time.Duration) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		now, err := resolveGrant(ctx, q, token, global)
		if err != nil {
			return err
		}
		if now != g {
			return files.ErrFormUpload
		}
		n, err := q.LinkFormUpload(ctx, sqlc.LinkFormUploadParams{ID: uuid.NewString(), GrantID: g.ID, FormID: g.Form, Tenant: g.Tenant, App: g.App, UploadID: id, Actor: g.User, ActorRole: g.Role})
		if err != nil {
			return err
		}
		if n != 1 {
			return files.ErrFormUpload
		}
		return nil
	})
}

func (s Runs) FormFileOwner(ctx context.Context, f domain.FormRecord, r domain.Recipient, id, method string) (domain.RunOwner, error) {
	if uuid.Validate(id) != nil {
		return domain.RunOwner{}, domain.ErrFormData
	}
	u, err := sqlc.New(s.Pool).FormFileOwner(ctx, sqlc.FormFileOwnerParams{Tenant: f.Tenant, App: f.App, FormID: f.ID, Recipient: r.ID, UploadID: id})
	if err != nil {
		return domain.RunOwner{}, noRow(err, domain.ErrFormData)
	}
	if (u.SourceUrl != "") != (method == "remote_url") {
		return domain.RunOwner{}, domain.ErrFormData
	}
	return domain.RunOwner{Tenant: f.Tenant, App: f.App, Run: f.Run, User: u.Actor, Role: u.ActorRole}, nil
}
