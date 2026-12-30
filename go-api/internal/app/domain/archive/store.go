package archive

import "context"

type Index interface {
	ArchiveIndex(context.Context, string, Period) ([]Bundle, error)
	RequestArchiveDeletion(context.Context, WorkspaceMonth) (string, error)
	PendingArchiveDeletions(context.Context) ([]WorkspaceMonth, error)
	ClaimArchiveDeletion(context.Context, WorkspaceMonth) ([]Bundle, error)
	FinishArchiveDeletion(context.Context, WorkspaceMonth, []Bundle, bool) error
}

type Queue interface {
	ArchiveDownloads(context.Context, string, []string) (map[string]Task, error)
	QueueArchive(context.Context, string, string, Month) (Task, error)
	DueArchives(context.Context) ([]Task, error)
	ClaimArchive(context.Context, Task) (Task, error)
	FinishArchive(context.Context, Task) error
	WithArchiveMonth(context.Context, WorkspaceMonth, func(context.Context, func() bool) error) (bool, error)
}
