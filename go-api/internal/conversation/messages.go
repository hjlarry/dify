package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type object = usecase.Object

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func messageThought(t sqlc.MessagePageThoughtsRow) object {
	return (domain.StoredThought{ID: t.ID, Message: t.MessageID, Chain: t.Chain, Position: t.Position, Created: t.CreatedAt.Time.Unix(), Thought: t.Thought, Answer: t.Answer, Tool: t.Tool, Input: t.ToolInput, Observation: t.Observation, Files: t.Files, Labels: t.ToolLabelsStr, Meta: t.ToolMetaStr}).Public()
}

func (s *Service) messageFile(f sqlc.MessagePageFilesRow) (object, error) {
	files := s.Workflows.Knowledge.Files
	var link string
	var size any
	var err error
	switch {
	case f.Found:
		size = f.Size
		if f.TransferMethod == "tool_file" {
			link, err = s.toolLink(f.FileID, f.Filename)
		} else {
			kind := "file"
			if f.Type == "image" {
				kind = "image"
			}
			link, err = files.URL(f.FileID, kind, false)
		}
	case f.TransferMethod == "remote_url" && f.FileID == "":
		if u, e := url.Parse(f.SourceUrl); e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			link = f.SourceUrl
			f.Filename = path.Base(u.Path)
		}
	}
	if err != nil {
		return nil, err
	}
	return object{"id": f.ID, "filename": f.Filename, "type": f.Type, "url": optional(link), "mime_type": optional(f.Media), "size": size,
		"transfer_method": f.TransferMethod, "belongs_to": f.BelongsTo, "upload_file_id": optional(f.FileID)}, nil
}

// Restore only typed file inputs, after validating ownership. Do not fetch
// a remote URL while reading historical data.
func (s *Service) Inputs(ctx context.Context, c domain.Caller, id string, raw json.RawMessage) (object, error) {
	var inputs object
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&inputs); err != nil {
		return nil, err
	}
	resolve := s.Workflows.InputFiles(run.RunOwner{Tenant: c.Tenant, App: c.App, User: c.User, Role: c.Role, Mode: c.Mode, Conversation: id})
	renew := func(item any) {
		f, ok := item.(object)
		if !ok || f["dify_model_identity"] != "__dify__file__" {
			return
		}
		ref, _ := f["reference"].(string)
		related, _ := f["related_id"].(string)
		if f["transfer_method"] == "remote_url" && ref == "" && related == "" {
			f["url"] = f["remote_url"]
			return
		}
		delete(f, "url")
		if file, err := resolve(ctx, f, false); err == nil {
			f["url"], f["related_id"], f["reference"] = file.URL, file.RelatedID(), file.Reference
		}
	}
	for _, v := range inputs {
		if items, ok := v.([]any); ok {
			for _, item := range items {
				renew(item)
			}
		} else {
			renew(v)
		}
	}
	return inputs, nil
}

func (s *Service) Messages(ctx context.Context, c domain.Caller, id, cursor string, limit int) (object, error) {
	rows, more, err := s.Store.Messages(ctx, c, id, cursor, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, m := range rows {
		ids[i] = m.ID
	}
	exchanges, err := s.directHandoffs(ctx, c, id, ids)
	if err != nil {
		return nil, err
	}
	cards, err := s.replyFiles(ctx, c, id, ids, false)
	if err != nil {
		return nil, err
	}
	data := make([]object, 0, len(rows))
	for _, m := range rows {
		v, err := s.message(ctx, c, id, m, cards[m.ID])
		if err != nil {
			return nil, err
		}
		if c.Mode == "agent" {
			applyHandoff(v, exchanges[m.ID], m.Status, m.Error, m.Metadata)
		}
		v["feedback"] = nil
		if m.Feedback != "" {
			v["feedback"] = object{"rating": m.Feedback}
		}
		v["total_tokens"] = int64(m.MessageTokens) + int64(m.AnswerTokens)
		v["total_price"] = optional(m.TotalPrice)
		v["currency"] = m.Currency
		data = append(data, v)
	}
	return object{"limit": limit, "has_more": more, "data": data}, nil
}

func (s *Service) message(ctx context.Context, c domain.Caller, id string, m repo.Message, cards []object) (object, error) {
	inputs, err := s.Inputs(ctx, c, id, json.RawMessage(m.Inputs))
	if err != nil {
		return nil, err
	}
	var meta object
	_ = json.Unmarshal([]byte(m.Metadata), &meta)
	resources, _ := meta["retriever_resources"].([]any)
	if resources == nil {
		resources = []any{}
	}
	thoughts := make([]object, len(m.Thoughts))
	for i, t := range m.Thoughts {
		thoughts[i] = messageThought(t)
	}
	attachments := make([]object, len(m.Files))
	for i, f := range m.Files {
		attachments[i], err = s.messageFile(f)
		if err != nil {
			return nil, err
		}
	}
	fs := s.Workflows.Knowledge.Files
	answer := fs.Preview.RenewMessageLinks(m.Answer, fs.BaseURL, time.Now())
	result := object{"id": m.ID, "conversation_id": id, "parent_message_id": optional(m.ParentID), "inputs": inputs, "query": m.Query, "answer": answer,
		"retriever_resources": resources, "created_at": m.CreatedAt.Time.Unix(), "agent_thoughts": thoughts, "message_files": append(attachments, cards...),
		"message_tokens": m.MessageTokens, "answer_tokens": m.AnswerTokens,
		"provider_response_latency": m.ProviderResponseLatency, "status": m.Status, "error": m.Error, "extra_contents": messageForms(m.Forms)}
	if c.Origin != "service-api" {
		result["metadata"] = meta
	}
	return result, nil
}
func (s *Service) toolLink(id, name string) (string, error) {
	files := s.Workflows.Knowledge.Files
	ext := path.Ext(name)
	if ext == "" {
		ext = ".bin"
	}
	link, err := files.Preview.ToolURI(id, ext, time.Now())
	if err != nil {
		return "", err
	}
	return strings.TrimRight(files.BaseURL, "/") + link, nil
}
