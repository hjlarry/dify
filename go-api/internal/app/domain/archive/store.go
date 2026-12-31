package archive

import (
	"context"
	"time"
)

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

type Files interface {
	Prepare(context.Context, Task, []Bundle, func() error) (int64, error)
	Discard(context.Context, Task) error
	Sign(context.Context, Task, time.Duration) (string, error)
	Purge(context.Context, WorkspaceMonth, []Bundle, func() error) error
}

// Maintenance uses the download worker's monthly lease. Keep producer
// and repair methods off the HTTP-facing index.
type SourceCount struct {
	Tenant      string
	Runs, Nodes int64
}

type HistoryStore interface {
	LegacyHistory(context.Context, string) (LegacyRun, error)
	ChangeLegacyHistory(context.Context, LegacyRun, Snapshot, bool, bool, func() bool) (int64, error)
	CheckHistoryShards(context.Context, Page, int) error
	HistoryPage(context.Context, Page) ([]CatalogEntry, error)
	ChangeHistory(context.Context, Change, func(context.Context) error, func() bool) (Action, error)
	ArchiveCounts(context.Context, Window) ([]SourceCount, error)
	ArchiveCandidates(context.Context, Window, []string, []string, Run, int32) ([]Run, error)
	ArchiveSnapshot(context.Context, Batch) (Snapshot, error)
	ArchiveIndex(context.Context, string, Period) ([]Bundle, error)
	RegisterArchive(context.Context, Stored) error
	WithArchiveMonth(context.Context, WorkspaceMonth, func(context.Context, func() bool) error) (bool, error)
}

type HistoryFiles interface {
	ReadLegacyHistory(context.Context, LegacyRun) (Snapshot, error)
	FindHistory(context.Context, Backfill) ([]CatalogEntry, error)
	InspectHistory(context.Context, CatalogEntry) (Stored, error)
	HistoryMarks(context.Context, CatalogEntry) (Marks, error)
	StartChange(context.Context, CatalogEntry, bool) error
	FinishChange(context.Context, CatalogEntry, bool) error
	Inventory(context.Context, WorkspaceMonth) (Inventory, error)
	ReadHistory(context.Context, WorkspaceMonth, Bundle) (Stored, Snapshot, error)
	PublishHistory(context.Context, Window, Batch, Snapshot, bool) (Stored, error)
	RefreshIndexes(context.Context, WorkspaceMonth, []Stored) error
}
