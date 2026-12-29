package usecase

import (
	"encoding/json"
	"maps"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type Object = map[string]any
type Emit func(kind string, body json.RawMessage) error

func Metadata(t domain.Turn, m run.Reply) (Object, error) {
	meta := Object{}
	if len(m.Metadata) > 0 && (json.Unmarshal(m.Metadata, &meta) != nil || meta == nil) {
		return nil, domain.ErrInvalid
	}
	delete(meta, "agent_stop_requested")
	delete(meta, "agent_stop_confirmed")
	if meta["retriever_resources"] == nil {
		meta["retriever_resources"] = []any{}
	}
	if meta["reasoning"] == nil {
		meta["reasoning"] = Object{}
	}
	if t.Origin != "service-api" && t.Origin != "debugger" {
		delete(meta, "usage")
		delete(meta, "annotation_reply")
		if sources, ok := meta["retriever_resources"].([]any); ok {
			for i, item := range sources {
				v, _ := item.(Object)
				public := Object{}
				for _, k := range []string{"dataset_id", "knowledge_fs_citation", "dataset_name", "document_id", "document_asset_id",
					"position", "data_source_type", "document_name", "document_revision", "document_version", "score", "hit_count", "word_count",
					"segment_position", "index_node_hash", "content", "page", "title", "files", "summary"} {
					public[k] = v[k]
				}
				public["segment_id"] = ""
				if id, ok := v["segment_id"]; ok {
					public["segment_id"] = id
				}
				sources[i] = public
			}
		}
	}
	return meta, nil
}

func ReplyFrame(t domain.Turn, m run.Reply, end run.StreamEvent, stream bool) (Object, error) {
	meta, err := Metadata(t, m)
	if err != nil {
		return nil, err
	}
	return replyFrame(t, m, end, stream, meta)
}

// The stream converter receives metadata already filtered for the audience.
func replyFrame(t domain.Turn, m run.Reply, end run.StreamEvent, stream bool, meta Object) (Object, error) {
	out := Object{"task_id": t.Task, "message_id": m.ID, "id": m.ID, "created_at": m.Created.Unix(), "metadata": meta, "conversation_id": m.Conversation}
	if stream {
		out["event"] = "message_end"
		out["files"] = []any{}
		return out, nil
	}
	out["event"], out["mode"], out["answer"] = "message", t.Mode, m.Answer
	if end.Kind == "workflow_paused" {
		var frame struct{ Data Object }
		if err := json.Unmarshal(end.Body, &frame); err != nil || frame.Data == nil {
			return nil, domain.ErrInvalid
		}
		out["event"] = "workflow_paused"
		out["workflow_run_id"] = t.Run
		data := maps.Clone(out)
		delete(data, "event")
		delete(data, "task_id")
		for _, k := range []string{"paused_nodes", "reasons", "status", "elapsed_time", "total_tokens", "total_steps"} {
			if k == "total_tokens" && t.Origin == "web-app" {
				continue
			}
			data[k] = frame.Data[k]
		}
		out["data"] = data
	}
	return out, nil
}
