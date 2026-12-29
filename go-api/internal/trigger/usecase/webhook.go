package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"time"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type WebhookStore interface {
	Webhook(context.Context, string, bool) (domain.WebhookRoute, error)
	WebhookFile(context.Context, domain.WebhookRoute, knowledge.Upload) error
}

type WebhookListener interface {
	NotifyWebhook(context.Context, domain.WebhookRoute, domain.Fields) (int, error)
}

type Webhooks struct {
	Store      WebhookStore
	Users      identity.AppUsers
	Files      uploads.Files
	Dispatcher Dispatcher
	Debug      WebhookListener
}

func (s Webhooks) Execute(ctx context.Context, route domain.WebhookRoute, r domain.Request) error {
	if err := route.Config.Validate(r.Method, r.Media, r.Headers, r.Query, r.Body); err != nil {
		return &InvalidInput{err}
	}
	// A draft with no uploads does not need an end user.
	var user identity.ServiceSubject
	if !route.Debug || len(r.Attachments) > 0 {
		var err error
		user, err = s.Users.AppUser(ctx, route.Tenant, route.App, "trigger", "")
		if err != nil {
			return err
		}
	}
	files := domain.Fields{}
	for key, a := range r.Attachments {
		file, err := s.saveFile(ctx, route, user.EndUserID, a)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// The legacy endpoint omits failed multipart attachments.
			if r.Media != domain.Binary {
				continue
			}
			r.Body["raw"] = nil
			if err := route.Config.ValidateRawBody(r.Body, r.Media); err != nil {
				return &InvalidInput{err}
			}
			continue
		}
		if r.Media == domain.Binary {
			r.Body["raw"] = file
		} else {
			files[key] = file
		}
	}
	data := domain.Fields{"method": r.Method, "headers": r.Headers, "query_params": r.Query, "body": r.Body, "files": files}
	inputs := domain.Fields{"webhook_data": data, "webhook_headers": r.Headers, "webhook_query_params": r.Query, "webhook_body": r.Body}
	if route.Debug {
		if s.Debug == nil {
			return domain.ErrNoListener
		}
		now := time.Now()
		n, err := s.Debug.NotifyWebhook(ctx, route, domain.Fields{
			"request_id": fmt.Sprintf("webhook_debug_%s_%d", route.ID, now.UnixMilli()), "timestamp": now.Unix(), "node_id": route.Node,
			"payload": domain.Fields{"inputs": inputs, "webhook_data": data, "method": r.Method},
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrNoListener
		}
		return nil
	}
	return s.Dispatcher.Dispatch(ctx, domain.Delivery{Tenant: route.Tenant, App: route.App, Workflow: route.Workflow, Node: route.Node, Kind: domain.WebhookTrigger, Actor: user.EndUserID, Role: "end_user", Session: user.SessionID, Inputs: inputs})
}

type InvalidInput struct{ error }

func (s Webhooks) saveFile(ctx context.Context, route domain.WebhookRoute, actor string, a domain.Attachment) (domain.Fields, error) {
	ext := ".bin"
	if options, _ := mime.ExtensionsByType(a.Media); len(options) > 0 {
		ext = options[0]
	}
	switch a.Media {
	case "text/plain":
		ext = ".txt"
	case "image/jpeg":
		ext = ".jpg"
	case domain.Binary:
		ext = ".bin"
	}
	id := uuid.NewString()
	u, err := s.Files.Limits.Prepare(knowledge.FileInput{Name: id + ext, Media: a.Media, Data: a.Data}, false)
	if err != nil {
		return nil, err
	}
	u.ID, u.Tenant, u.Actor = id, route.Tenant, actor
	u.Key = "tools/" + u.Tenant + "/" + id + ext
	err = s.Files.PersistTool(ctx, u, a.Data, func(ctx context.Context, file knowledge.Upload) error {
		return s.Store.WebhookFile(ctx, route, file)
	})
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(engine.File{Type: run.MaterialKind(u.Media), TransferMethod: "tool_file", Reference: engine.FileReference(id), Filename: u.Name, Extension: ext, MIMEType: u.Media, Size: u.Size})
	if err != nil {
		return nil, err
	}
	return domain.DecodeFields(raw)
}
