package domain

import (
	"context"
	"time"
)

type ExternalFileStore interface {
	PlanExternalFile(context.Context, Scope, *ExternalFile, int, int) error
	CompleteExternalFile(context.Context, Scope, ExternalFile, bool) error
	ExternalFileAccess(context.Context, Scope, string, string, string, string, int) (ExternalFile, error)
	ExternalInput(context.Context, *ExternalRun, string) (ExternalFile, error)
	ReleaseExternalFile(context.Context, Scope, string) error
	LeaveExternalPage(context.Context, Scope, string) error
	CleanupExternal(context.Context, time.Time, int) ([]ExternalFile, error)
	DiscardExternalFile(context.Context, ExternalFile) error
}

type ExternalFile struct {
	ID, File, Tenant, Agent, Owner, Role, Page, Purpose, Invocation, Artifact string
	Part, Generation, Size                                                    int
	Key, Storage, Media, Name, Extension, Digest                              string
	Expires                                                                   time.Time
	Value                                                                     map[string]any
}

func PublishedExternalFile(value any, id string) bool {
	switch v := value.(type) {
	case map[string]any:
		if v["dify_model_identity"] == "__dify__file__" && v["upload_file_id"] == id {
			return true
		}
		for _, x := range v {
			if PublishedExternalFile(x, id) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if PublishedExternalFile(x, id) {
				return true
			}
		}
	}
	return false
}
