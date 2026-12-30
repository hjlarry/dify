package archive

import "context"

type Index interface {
	ArchiveIndex(context.Context, string, Period) ([]Bundle, error)
	RequestArchiveDeletion(context.Context, WorkspaceMonth) (string, error)
	PendingArchiveDeletions(context.Context) ([]WorkspaceMonth, error)
	ClaimArchiveDeletion(context.Context, WorkspaceMonth) ([]Bundle, error)
	FinishArchiveDeletion(context.Context, WorkspaceMonth, []Bundle, bool) error
}
