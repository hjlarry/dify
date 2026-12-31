package adapter

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

const historyRoot = "workflow-runs/v2"

var manifestKey = regexp.MustCompile(`^workflow-runs/v2/tenant_prefix=([0-9a-f])/tenant_id=([0-9a-f-]{36})/year=([0-9]{4})/month=([0-9]{2})/shard=([^/]+)/bundle=([^/]+)/manifest[.]json$`)

func historyRoots(f archive.Backfill) []string {
	var roots []string
	for _, id := range f.Tenants {
		root := historyRoot + "/tenant_prefix=" + id[:1] + "/tenant_id=" + id
		if f.Year > 0 {
			root += fmt.Sprintf("/year=%04d", f.Year)
		}
		if f.Month > 0 {
			root += fmt.Sprintf("/month=%02d", f.Month)
		}
		roots = append(roots, root)
	}
	for _, p := range f.Prefixes {
		roots = append(roots, historyRoot+"/tenant_prefix="+p)
	}
	if len(roots) == 0 {
		return []string{historyRoot}
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}

func (a ArchiveFiles) FindHistory(ctx context.Context, f archive.Backfill) ([]archive.CatalogEntry, error) {
	if !f.Valid() {
		return nil, archive.ErrScope
	}
	var entries []archive.CatalogEntry
	for _, root := range historyRoots(f) {
		keys, err := a.Bundles.ListTree(ctx, root)
		if err != nil {
			return nil, err
		}
		slices.Sort(keys)
		for _, key := range slices.Compact(keys) {
			if !strings.HasSuffix(key, "/manifest.json") {
				continue
			}
			parts := manifestKey.FindStringSubmatch(key)
			if parts == nil || !strings.HasPrefix(key, root+"/") || parts[1] != parts[2][:1] {
				return nil, errArchiveScope
			}
			year, _ := strconv.Atoi(parts[3])
			month, _ := strconv.Atoi(parts[4])
			m := archive.WorkspaceMonth{Tenant: parts[2], Period: archive.Period{Year: year, Month: month}}
			b := archive.Bundle{Period: m.Period, Ref: archive.Ref{Shard: parts[5], Bundle: parts[6]}}
			if _, err := bundlePrefix(m, b); err != nil {
				return nil, err
			}
			if f.Includes(m) {
				entries = append(entries, archive.CatalogEntry{Tenant: m.Tenant, Bundle: b})
			}
		}
	}
	return entries, nil
}

func (a ArchiveFiles) InspectHistory(ctx context.Context, row archive.CatalogEntry) (archive.Stored, error) {
	m := archive.WorkspaceMonth{Tenant: row.Tenant, Period: row.Period}
	manifest, err := a.manifest(ctx, m, row.Bundle)
	if err != nil {
		return archive.Stored{}, err
	}
	return manifest.stored()
}
