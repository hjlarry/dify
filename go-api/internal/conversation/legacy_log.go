package conversation

import (
	"context"
	"encoding/json"
	"path"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func agentLogTime(t time.Time) string {
	if t.Nanosecond() != 0 {
		return t.Format("2006-01-02T15:04:05.000000")
	}
	return t.Format("2006-01-02T15:04:05")
}

func (s *Service) LegacyAgentLog(ctx context.Context, c domain.Caller, conversation, id string) (object, error) {
	log, err := s.Store.LegacyLog(ctx, c, conversation, id)
	if err != nil {
		return nil, err
	}
	row := log.Meta
	config := struct {
		Enabled  *bool
		Strategy string
		Tools    []domain.AgentTool
	}{Strategy: "react"}
	if json.Unmarshal([]byte(row.AgentMode), &config) != nil || config.Enabled == nil {
		return nil, domain.ErrConfig
	}
	tools := map[string]provider.ToolRef{}
	for _, tool := range config.Tools {
		if _, ok := tools[tool.Name]; tool.Enabled && !ok {
			tools[tool.Name] = provider.ToolRef{Kind: tool.Provider, ID: tool.ID}
		}
	}
	zone, err := time.LoadLocation(row.Zone)
	if err != nil {
		return nil, err
	}
	start := row.CreatedAt.Time.In(zone)
	iterations := make([]object, len(log.Thoughts))
	var calls []domain.LoggedToolCall
	var sources []provider.ToolRef
	for i, r := range log.Thoughts {
		activity := log.Thought(i).LoggedCalls(tools)
		data := make([]object, len(activity))
		for j, call := range activity {
			data[j] = call.Fields
			if call.Source.ID != "" {
				calls = append(calls, call)
				sources = append(sources, call.Source)
			}
		}
		var files []any
		if json.Unmarshal([]byte(r.Files), &files) != nil || files == nil {
			files = []any{}
		}
		iterations[i] = object{"tokens": r.Tokens, "thought": r.Thought, "created_at": agentLogTime(r.CreatedAt.Time), "files": files,
			"tool_raw": object{"inputs": r.ToolInput, "outputs": r.Observation}, "tool_calls": data}
	}
	icons, err := s.Workflows.Providers.ToolLogIcons(ctx, c.Tenant, sources)
	if err != nil {
		return nil, err
	}
	for _, call := range calls {
		if icon, ok := icons[call.Source]; ok {
			call.Fields["tool_icon"] = icon
		}
	}
	files := make([]object, len(log.Files))
	for i, f := range log.Files {
		file, err := s.messageFile(f)
		if err != nil {
			return nil, err
		}
		filename, _ := file["filename"].(string)
		file["dify_model_identity"], file["extension"] = "__dify__file__", optional(path.Ext(filename))
		file["reference"], file["related_id"] = optional(f.FileID), optional(f.FileID)
		file["remote_url"] = nil
		if f.TransferMethod == "remote_url" {
			file["remote_url"] = file["url"]
		}
		if file["size"] == nil {
			file["size"] = -1
		}
		files[i] = file
	}
	meta := object{"status": "success", "executor": row.Executor, "start_time": agentLogTime(start) + start.Format("-07:00"),
		"elapsed_time": row.ProviderResponseLatency, "total_tokens": row.TotalTokens, "agent_mode": config.Strategy, "iterations": len(iterations)}
	return object{"meta": meta, "iterations": iterations, "files": files}, nil
}
