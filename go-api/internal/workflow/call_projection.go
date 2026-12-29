package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

// Replaying a reference never expands scope. Require the original successful
// publication and current actor and file authorization, even after a pause.
func (s *Service) publishedTool(ctx context.Context, publication repo.OutputPublication) (knowledge.Upload, func(string) (string, error), error) {
	o, err := s.ReopenCallFile(ctx, publication.Launch, publication.Native, "", false)
	if err != nil {
		return knowledge.Upload{}, nil, err
	}
	u, err := s.CallContent(ctx, o, "tool_file", publication.FileID)
	if err != nil || u.AgentRun == "" {
		return knowledge.Upload{}, nil, domain.ErrCallFileDenied
	}
	return u, s.callDownloadURI(o), nil
}

func (s *Service) outputLinks(ctx context.Context, p domain.Principal, run, step string, body json.RawMessage) json.RawMessage {
	if !bytes.Contains(body, []byte("__dify__file__")) || !bytes.Contains(body, []byte("tool_file")) || s.Knowledge == nil {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if dec.Decode(&value) != nil {
		return body
	}
	if s.refreshToolLinks(ctx, p, run, step, value) {
		if data, err := json.Marshal(value); err == nil {
			return data
		}
	}
	return body
}

func (s *Service) refreshToolLinks(ctx context.Context, p domain.Principal, run, step string, value any) bool {
	refs := map[string][]engine.Fields{}
	var visit func(any)
	visit = func(raw any) {
		switch v := raw.(type) {
		case engine.Fields:
			if v["dify_model_identity"] == "__dify__file__" && v["transfer_method"] == "tool_file" && v["url"] == nil {
				ref, _ := v["reference"].(string)
				if id, err := domain.MaterialID(ref); err == nil && v["related_id"] == id {
					refs[id] = append(refs[id], v)
				}
				return
			}
			for _, x := range v {
				visit(x)
			}
		case []any:
			for _, x := range v {
				visit(x)
			}
		}
	}
	visit(value)
	if len(refs) == 0 || s.Knowledge == nil {
		return false
	}
	rows, err := s.Runs.OutputPublications(ctx, p, run, step, slices.Collect(maps.Keys(refs)))
	if err != nil {
		return false
	}
	changed := false
	for _, row := range rows {
		_, sign, err := s.publishedTool(ctx, row)
		if err != nil {
			continue
		}
		uri, err := sign(row.FileID)
		if err != nil {
			continue
		}
		for _, dest := range refs[row.FileID] {
			dest["url"] = strings.TrimRight(s.Knowledge.Files.BaseURL, "/") + uri
			changed = true
		}
	}
	return changed
}

func (s *Service) DebugResult(ctx context.Context, p domain.Principal, workflow, node, id string) (json.RawMessage, error) {
	raw, err := s.Runs.DebugResult(ctx, p, workflow, node, id)
	if err != nil {
		return nil, err
	}
	var header struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return nil, domain.ErrNoRun
	}
	return s.outputLinks(ctx, p, "", header.ID, raw), nil
}

func (s *Service) restorePublications(files *adapter.Files, o domain.RunOwner) {
	files.RestoreTool = func(ctx context.Context, id string) (knowledge.Upload, func(string) (string, error), error) {
		rows, err := s.Runs.OutputPublications(ctx, o.Principal(), o.Run, "", []string{id})
		if err != nil || len(rows) != 1 {
			return knowledge.Upload{}, nil, domain.ErrCallFileDenied
		}
		return s.publishedTool(ctx, rows[0])
	}
}

// Subscriptions read only committed frames. Reissue temporary downloads for
// the owning principal after the event reader has released its transaction.
func (s *Service) Events(ctx context.Context, p domain.Principal, id string, after int64, n int) ([]domain.StreamEvent, error) {
	events, err := s.Runs.Events(ctx, p, id, after, n)
	if err != nil {
		return nil, err
	}
	for i := range events {
		events[i].Body = s.outputLinks(ctx, p, id, "", events[i].Body)
	}
	return events, nil
}
func (s *Service) StreamState(ctx context.Context, p domain.Principal, id string, include, details bool) (domain.StreamState, error) {
	state, err := s.Runs.StreamState(ctx, p, id, include, details)
	if err != nil {
		return domain.StreamState{}, err
	}
	state.Run.Outputs = s.outputLinks(ctx, p, id, "", state.Run.Outputs)
	for _, node := range state.Nodes {
		if node.Details != nil {
			s.refreshToolLinks(ctx, p, id, "", node.Details)
		}
	}
	return state, nil
}
