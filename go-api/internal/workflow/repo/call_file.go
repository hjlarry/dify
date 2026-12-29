package repo

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func describeDelivery(row sqlc.AgentCallFile) domain.CallFile {
	return domain.CallFile{Reference: engine.FileReference(row.FileID.String()), Name: row.Name, Media: row.MimeType, Size: row.Size, Source: row.SourceUrl}
}

func deliveredFiles(ctx context.Context, q *sqlc.Queries, p domain.CallParent, ids []string) (map[string][]domain.CallFile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if !p.Valid() {
		return nil, domain.ErrCallUnavailable
	}
	rows, err := q.DeliveredCallFiles(ctx, sqlc.DeliveredCallFilesParams{Tenant: p.Tenant, Launch: p.ID, Root: p.Root, Ids: ids})
	if err != nil {
		return nil, err
	}
	files := map[string][]domain.CallFile{}
	for _, row := range rows {
		id := row.CallID.String()
		files[id] = append(files[id], describeDelivery(row))
	}
	return files, nil
}

func (s Runs) CallProducerKey(ctx context.Context, tenant, run, id string) (string, error) {
	if !domain.CallUUID(tenant) || !domain.CallUUID(run) || !domain.CallUUID(id) {
		return "", domain.ErrCallFileDenied
	}
	key, err := sqlc.New(s.Pool).CallProducerKey(ctx, sqlc.CallProducerKeyParams{Tenant: tenant, Native: run, FileID: id})
	return key, noRow(err, domain.ErrCallFileDenied)
}

func (s Runs) PublishCallFile(ctx context.Context, p domain.CallParent, child domain.ChildIdentity, id, key string, slot *domain.FileSlot) (domain.CallFile, error) {
	var out domain.CallFile
	err := s.withCall(ctx, p, child.ID, func(q *sqlc.Queries, c lockedCall) error {
		state, err := c.authorizeChild(child)
		if err != nil || state != "" || !c.feedable(time.Now()) || !domain.CallUUID(id) {
			return domain.ErrCallFileDenied
		}
		f, err := q.PublishCallFile(ctx, sqlc.PublishCallFileParams{Tenant: p.Tenant, CallID: child.ID, FileID: id, Native: child.Run, ObjectKey: key})
		if err != nil {
			return noRow(err, domain.ErrCallFileDenied)
		}
		if slot != nil {
			slots, err := slot.Bind(c.row.OutputFileSlots, id)
			if err != nil {
				return err
			}
			if slots != nil {
				if err = expectOne(q.StoreCallSlots(ctx, sqlc.StoreCallSlotsParams{Tenant: p.Tenant, CallID: child.ID, Slots: slots})); err != nil {
					return err
				}
			}
		}
		out = describeDelivery(f)
		return nil
	})
	return out, err
}

func (s Runs) ReplyDeliveries(ctx context.Context, p domain.Principal, conversation string, messages []string) ([]domain.ReplyDelivery, error) {
	if len(messages) == 0 {
		return nil, nil
	}
	if !p.Valid() || !domain.CallUUID(conversation) || len(messages) > 100 {
		return nil, domain.ErrCallFileDenied
	}
	roots := make([]string, len(messages))
	for i, id := range messages {
		if !domain.CallUUID(id) {
			return nil, domain.ErrCallFileDenied
		}
		roots[i] = domain.AgentMessageLaunch(p.App, id)
	}
	rows, err := sqlc.New(s.Pool).AgentReplyDeliveries(ctx, sqlc.AgentReplyDeliveriesParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.StoredRole(), Conversation: conversation, Launches: roots})
	if err != nil {
		return nil, err
	}
	var files []domain.ReplyDelivery
	for _, r := range rows {
		if r.Launch != domain.AgentMessageLaunch(p.App, r.MessageID) {
			continue
		}
		files = append(files, domain.ReplyDelivery{Launch: r.Launch, Native: r.Native, Message: r.MessageID, ID: r.FileID, Name: r.Name, Media: r.MimeType, Size: r.Size, Key: r.FileKey})
	}
	return files, nil
}
