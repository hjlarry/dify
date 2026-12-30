// Package archive models the tenant-scoped Dify monthly workflow log index.
package archive

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const (
	Pending    = "pending"
	Processing = "processing"
	Failed     = "failed"
	Ready      = "ready"
	Completed  = "completed"
)

type Period struct {
	Year  int `json:"year"`
	Month int `json:"month"`
}

func (p Period) Valid() bool    { return p.Year >= 1 && p.Year <= 9999 && p.Month >= 1 && p.Month <= 12 }
func (p Period) String() string { return fmt.Sprintf("%04d-%02d", p.Year, p.Month) }

type Ref struct {
	Shard  string `json:"shard"`
	Bundle string `json:"bundle_id"`
}

type Bundle struct {
	Period
	Ref
	CatalogID         string
	Runs, Rows, Bytes int64
	ArchivedAt        time.Time
	Deletion          string
}

type Month struct {
	Period
	Bundles           []Bundle
	Runs, Rows, Bytes int64
	Latest            time.Time
	Deletion          string
}

func deletionPriority(status string) int {
	switch status {
	case Failed:
		return 3
	case Processing:
		return 2
	case Pending:
		return 1
	case "":
		return 0
	}
	return 4
}

// Group keeps the query order within a month, including distinct shards
// with the same bundle ID. Any outstanding deletion hides that month’s ZIP.
func Group(rows []Bundle) []Month {
	byPeriod := make(map[Period]int)
	months := make([]Month, 0)
	for _, row := range rows {
		idx, ok := byPeriod[row.Period]
		if !ok {
			idx = len(months)
			byPeriod[row.Period] = idx
			months = append(months, Month{Period: row.Period})
		}
		m := &months[idx]
		m.Bundles = append(m.Bundles, row)
		m.Runs += row.Runs
		m.Rows += row.Rows
		m.Bytes += row.Bytes
		if m.Latest.Before(row.ArchivedAt) {
			m.Latest = row.ArchivedAt
		}
		if deletionPriority(row.Deletion) > deletionPriority(m.Deletion) {
			m.Deletion = row.Deletion
		}
	}
	slices.SortFunc(months, func(a, b Month) int {
		if a.Year != b.Year {
			return b.Year - a.Year
		}
		return b.Month - a.Month
	})
	return months
}

// DownloadID includes the format and all shard identities so adding a bundle
// invalidates the cached monthly result regardless of enumeration order.
func (m Month) DownloadID(tenant string) string {
	if len(m.Bundles) == 0 {
		return ""
	}
	refs := make([]string, len(m.Bundles))
	for i, row := range m.Bundles {
		refs[i] = row.Shard + ":" + row.Bundle
	}
	slices.Sort(refs)
	data, err := pyjson.CompactASCII(map[string]any{"tenant_id": tenant, "year": m.Year, "month": m.Month, "bundle_refs": refs, "download_format_version": "v1"})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(data))
	return fmt.Sprintf("%x", sum[:16])
}

type WorkspaceMonth struct {
	Tenant string
	Period
}
