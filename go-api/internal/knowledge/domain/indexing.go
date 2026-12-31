package domain

import (
	"errors"
	"slices"
)

var ErrVectorRoute = errors.New("vector index route is missing or invalid")
var ErrIndexChanged = errors.New("document or index changed while processing")
var ErrNoChunks = errors.New("no readable segments were extracted")

const (
	PendingFiles      = "_pending_upload_cleanup_ids"
	NotionRecoverable = "_notion_sync_recoverable_index"
	NotionPending     = "pending_last_edited_time"
)

func (d IndexSource) Pending() bool {
	return !d.Archived && !d.Paused && slices.Contains([]string{"waiting", "parsing", "cleaning", "splitting", "indexing"}, d.Status)
}
func (d IndexSource) CanRestoreNotion() bool {
	return d.Source.Type == "notion_import" && d.Enabled && d.Completed && d.Status == "waiting" && d.Source.Info[NotionRecoverable] == true
}

type IndexChunk struct {
	SegmentInput
	Children []string
}

type IngestStep struct {
	Next, Version, Reason string
	Chunks                []IndexChunk
}

func (j Job) IDs(field string) []string {
	values, _ := j.Details[field].([]any)
	ids := make([]string, 0, len(values))
	for _, v := range values {
		if s := Text(v); s != "" {
			ids = append(ids, s)
		}
	}
	return ids
}

func (k Index) SameStore(other Index) bool {
	return k.Tenant == other.Tenant && k.Dataset == other.Dataset && k.Technique == other.Technique && k.Model == other.Model && k.ModelProvider == other.ModelProvider && k.Backend == other.Backend && k.Collection == other.Collection && k.Lindorm == other.Lindorm && k.Multimodal == other.Multimodal && k.KeywordNumber == other.KeywordNumber
}
