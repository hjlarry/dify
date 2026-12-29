package domain

import "context"

// BindingFiles reads one previously authorized Agent workspace. A download
// yields a ToolFile reference. The caller must resolve it within its tenant.
type BindingFiles interface {
	ListBindingFiles(ctx context.Context, ref, path string) (BindingList, error)
	ReadBindingFile(ctx context.Context, ref, path string) (BindingRead, error)
	DownloadBindingFile(ctx context.Context, ref, path string, identity map[string]any) (string, error)
}

type BindingEntry struct {
	Name  *string `json:"name"`
	Type  string  `json:"type"`
	Size  *int64  `json:"size"`
	MTime *int64  `json:"mtime"`
}

type BindingList struct {
	Path      *string        `json:"path"`
	Entries   []BindingEntry `json:"entries"`
	Truncated *bool          `json:"truncated"`
}
type BindingRead struct {
	Path      *string `json:"path"`
	Size      *int64  `json:"size"`
	Truncated *bool   `json:"truncated"`
	Binary    *bool   `json:"binary"`
	Text      *string `json:"text"`
}

type AgentBackendFailure struct {
	Status        int
	Code, Message string
}

func (e *AgentBackendFailure) Error() string { return e.Message }
