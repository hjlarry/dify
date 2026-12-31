package archive

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrScope = errors.New("invalid workflow archive scope")

// Window is a half-open UTC interval. A zero start is unbounded. The
// 1.21.1 scanner partitions by the last hex digit of the run UUID.
type Window struct {
	Start, End    time.Time
	Shard, Shards int
}

func (w Window) Valid() bool {
	return w.Shards >= 1 && w.Shards <= 16 && w.Shard >= 0 && w.Shard < w.Shards &&
		!w.End.IsZero() && w.Start.Before(w.End) && w.Start.Nanosecond()%1000 == 0 && w.End.Nanosecond()%1000 == 0
}

func (w Window) ShardName() string { return fmt.Sprintf("%02d-of-%02d", w.Shard, w.Shards) }

// ISO matches datetime.isoformat(), which emits either six fractional
// digits or no decimal point. Database timestamps are naive UTC.
func ISO(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.UTC().Format("2006-01-02T15:04:05")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000")
}

func (w Window) Campaign() string {
	start := "unbounded"
	if !w.Start.IsZero() {
		start = ISO(w.Start) + "Z"
	}
	return start + "_" + ISO(w.End) + "Z"
}

type Run struct {
	Tenant, ID string
	Created    time.Time
}

type Batch struct {
	WorkspaceMonth
	Ref
	Runs []Run
}

func (b Batch) IDs() []string {
	ids := make([]string, len(b.Runs))
	for i, r := range b.Runs {
		ids[i] = r.ID
	}
	return ids
}

func BundleID(ids []string) string {
	digest := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return fmt.Sprintf("%x", digest[:8])
}

// Batches preserves first appearance of a workspace/month in this page.
// The object name depends on (created_at,id) order, including timestamp ties.
func (w Window) Batches(page []Run) ([]Batch, error) {
	if !w.Valid() {
		return nil, ErrScope
	}
	var groups []Batch
	seen := make(map[string]bool, len(page))
	index := map[WorkspaceMonth]int{}
	for _, r := range page {
		id, err := uuid.Parse(r.ID)
		tenant, tenantErr := uuid.Parse(r.Tenant)
		if err != nil || tenantErr != nil || id.String() != r.ID || tenant.String() != r.Tenant ||
			int(id[15]&15)%w.Shards != w.Shard || seen[r.ID] || r.Created.IsZero() ||
			r.Created.Nanosecond()%1000 != 0 || r.Created.Before(w.Start) || !r.Created.Before(w.End) {
			return nil, ErrScope
		}
		seen[r.ID] = true
		at := r.Created.UTC()
		month := WorkspaceMonth{Tenant: r.Tenant, Period: Period{Year: at.Year(), Month: int(at.Month())}}
		i, ok := index[month]
		if !ok {
			i = len(groups)
			index[month] = i
			groups = append(groups, Batch{WorkspaceMonth: month, Ref: Ref{Shard: w.ShardName()}})
		}
		groups[i].Runs = append(groups[i].Runs, r)
	}
	for i := range groups {
		b := &groups[i]
		slices.SortFunc(b.Runs, func(a, b Run) int {
			if n := a.Created.Compare(b.Created); n != 0 {
				return n
			}
			return strings.Compare(a.ID, b.ID)
		})
		b.Bundle = BundleID(b.IDs())
	}
	return groups, nil
}
