package usecase

import (
	"context"
	"errors"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

type ArchivePlans interface {
	Plans(context.Context, []string) (map[string]string, error)
}

type Archiver struct {
	Store   archive.HistoryStore
	Files   archive.HistoryFiles
	Edition string
	Billing ArchivePlans
}

type ArchiveScan struct {
	Window            archive.Window
	Tenants, Prefixes []string
	Batch             int32
	Workers, Limit    int
	Dry               bool
}

type ArchiveReport struct {
	Scanned, Unpaid, Existing, Reconciled, Bundles int
	Runs, Rows, Bytes                              int64
}

// Self-hosted editions do not use Cloud plans. A missing billing result
// must not silently mark the page complete.
func (a Archiver) paid(ctx context.Context, ids []string) (map[string]bool, error) {
	paid := make(map[string]bool, len(ids))
	switch a.Edition {
	case "COMMUNITY", "ENTERPRISE":
		for _, id := range ids {
			paid[id] = true
		}
	case "CLOUD":
		if a.Billing == nil {
			return nil, archive.ErrScope
		}
		plans, err := a.Billing.Plans(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			switch plans[id] {
			case "professional", "team":
				paid[id] = true
			case "sandbox":
			default:
				return nil, errors.New("missing workflow archive subscription")
			}
		}
	default:
		return nil, archive.ErrScope
	}
	return paid, nil
}

func (a Archiver) Archive(ctx context.Context, scan ArchiveScan) (ArchiveReport, error) {
	var report ArchiveReport
	if !scan.Window.Valid() || scan.Workers < 1 || scan.Batch < 1 || scan.Limit < 0 || a.Store == nil || a.Files == nil {
		return report, archive.ErrScope
	}
	var cursor archive.Run
	var selected int
	for scan.Limit == 0 || selected < scan.Limit {
		page, err := a.Store.ArchiveCandidates(ctx, scan.Window, scan.Tenants, scan.Prefixes, cursor, scan.Batch)
		if err != nil || len(page) == 0 {
			return report, err
		}
		cursor = page[len(page)-1]
		tenants := make([]string, len(page))
		for i, r := range page {
			tenants[i] = r.Tenant
		}
		slices.Sort(tenants)
		paid, err := a.paid(ctx, slices.Compact(tenants))
		if err != nil {
			return report, err
		}
		eligible := page[:0]
		for _, r := range page {
			report.Scanned++
			if !paid[r.Tenant] {
				report.Unpaid++
				continue
			}
			eligible = append(eligible, r)
			selected++
			if selected == scan.Limit {
				break
			}
		}
		batches, err := scan.Window.Batches(eligible)
		if err != nil {
			return report, err
		}
		group, work := errgroup.WithContext(ctx)
		group.SetLimit(min(scan.Workers, max(1, len(batches))))
		results := make([]ArchiveReport, len(batches))
		for i, b := range batches {
			group.Go(func() error {
				return a.archiveBatch(work, scan, b, &results[i])
			})
		}
		err = group.Wait()
		for _, r := range results {
			report.Reconciled += r.Reconciled
			report.Existing += r.Existing
			report.Bundles += r.Bundles
			report.Runs += r.Runs
			report.Rows += r.Rows
			report.Bytes += r.Bytes
		}
		if err != nil || len(page) < int(scan.Batch) {
			return report, err
		}
	}
	return report, nil
}

func (a Archiver) archiveBatch(ctx context.Context, scan ArchiveScan, b archive.Batch, report *ArchiveReport) error {
	if scan.Dry {
		return a.publish(ctx, scan, b, nil, report)
	}
	ok, err := a.Store.WithArchiveMonth(ctx, b.WorkspaceMonth, func(ctx context.Context, renew func() bool) error {
		inventory, err := a.reconcile(ctx, b.WorkspaceMonth, renew, report)
		if err != nil {
			return err
		}
		runs := slices.DeleteFunc(b.Runs, func(r archive.Run) bool { return inventory.Seen[r.ID] })
		report.Existing = len(b.Runs) - len(runs)
		if len(runs) == 0 {
			return nil
		}
		remaining, err := scan.Window.Batches(runs)
		if err != nil {
			return err
		}
		return a.publish(ctx, scan, remaining[0], renew, report)
	})
	if err == nil && !ok {
		return errArchiveChanged
	}
	return err
}

func (a Archiver) publish(ctx context.Context, scan ArchiveScan, b archive.Batch, renew func() bool, report *ArchiveReport) error {
	data, err := a.Store.ArchiveSnapshot(ctx, b)
	if err != nil {
		return err
	}
	if !scan.Dry && !renew() {
		return errArchiveChanged
	}
	row, err := a.Files.PublishHistory(ctx, scan.Window, b, data, scan.Dry)
	if err != nil {
		return err
	}
	if !scan.Dry {
		if !renew() {
			return errArchiveChanged
		}
		if err = a.Files.RefreshIndexes(ctx, b.WorkspaceMonth, []archive.Stored{row}); err != nil {
			return err
		}
		if !renew() {
			return errArchiveChanged
		}
		if err = a.Store.RegisterArchive(ctx, row); err != nil {
			return err
		}
	}
	report.Bundles++
	report.Runs += row.Runs
	report.Bytes += row.Bytes
	report.Rows += row.Rows
	return nil
}

func sameMetrics(b archive.Bundle, entry archive.Stored) bool {
	return b.Runs == entry.Runs && b.Rows == entry.Rows && b.Bytes == entry.Bytes && b.ArchivedAt.Equal(entry.ArchivedAt)
}

// Repair an interrupted publication even when a retry uses a different
// batch size. Verify every table before a missing catalog row is exposed.
func (a Archiver) reconcile(ctx context.Context, m archive.WorkspaceMonth, renew func() bool, report *ArchiveReport) (archive.Inventory, error) {
	var empty archive.Inventory
	rows, err := a.Store.ArchiveIndex(ctx, m.Tenant, m.Period)
	if err != nil {
		return empty, err
	}
	catalog := make(map[archive.Ref]archive.Bundle, len(rows))
	for _, row := range rows {
		if row.Deletion != "" {
			return empty, errArchiveChanged
		}
		catalog[row.Ref] = row
	}
	inv, err := a.Files.Inventory(ctx, m)
	if err != nil {
		return empty, err
	}
	var repair []archive.Stored
	for _, entry := range inv.Entries {
		b, ok := catalog[entry.Ref]
		delete(catalog, entry.Ref)
		if ok && sameMetrics(b, entry) {
			continue
		}
		checked, _, err := a.Files.ReadHistory(ctx, m, entry.Bundle)
		if err != nil {
			return empty, err
		}
		if !sameMetrics(checked.Bundle, entry) || !slices.Equal(checked.IDs, entry.IDs) {
			return empty, errArchiveChanged
		}
		repair = append(repair, checked)
	}
	if len(catalog) > 0 || !renew() {
		return empty, errArchiveChanged
	}
	if err = a.Files.RefreshIndexes(ctx, m, inv.Entries); err != nil {
		return empty, err
	}
	for _, row := range repair {
		if !renew() {
			return empty, errArchiveChanged
		}
		if err = a.Store.RegisterArchive(ctx, row); err != nil {
			return empty, err
		}
		report.Reconciled++
	}
	return inv, nil
}

type ArchivePrefix struct {
	Paid, Unpaid int
	Runs, Nodes  int64
}

// Plan reports source counts including unpaid and previously archived
// runs. The paid counts determine rollout eligibility, not the row counts.
func (a Archiver) Plan(ctx context.Context, w archive.Window) (map[byte]ArchivePrefix, error) {
	counts, err := a.Store.ArchiveCounts(ctx, w)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(counts))
	for i, row := range counts {
		if row.Tenant == "" {
			return nil, archive.ErrScope
		}
		ids[i] = row.Tenant
	}
	paid, err := a.paid(ctx, ids)
	if err != nil {
		return nil, err
	}
	prefixes := map[byte]ArchivePrefix{}
	for _, row := range counts {
		prefix := row.Tenant[0]
		p := prefixes[prefix]
		p.Runs += row.Runs
		p.Nodes += row.Nodes
		if paid[row.Tenant] {
			p.Paid++
		} else {
			p.Unpaid++
		}
		prefixes[prefix] = p
	}
	return prefixes, nil
}
