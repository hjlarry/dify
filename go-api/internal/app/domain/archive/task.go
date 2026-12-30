package archive

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Download is the public projection. The task identity, bundle selectors,
// requesting account and object key remain private to the Redis record.
type Download struct {
	Period
	ID       string     `json:"download_id"`
	Count    int        `json:"bundle_count"`
	Bytes    int64      `json:"archive_bytes"`
	Status   string     `json:"status"`
	Filename *string    `json:"file_name"`
	Size     *int64     `json:"file_size_bytes"`
	Error    *string    `json:"error"`
	Created  time.Time  `json:"created_at"`
	Updated  time.Time  `json:"updated_at"`
	Expires  time.Time  `json:"expires_at"`
	Started  *time.Time `json:"started_at"`
	Finished *time.Time `json:"finished_at"`
}

type Task struct {
	Download
	Tenant    string   `json:"tenant_id"`
	Actor     string   `json:"requested_by"`
	IDs       []string `json:"bundle_ids"`
	Refs      []Ref    `json:"bundle_refs,omitempty"`
	Key       string   `json:"storage_key,omitempty"`
	Job       string   `json:"celery_task_id,omitempty"`
	Execution string   `json:"execution_id,omitempty"`
	Attempts  int      `json:"attempt_count"`
}

func token() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }

func (t Task) Valid(tenant, id string, now time.Time) bool {
	if t.Tenant != tenant || t.ID != id || len(id) != 32 || !t.Period.Valid() || t.Count <= 0 || t.Bytes < 0 || len(t.IDs) != t.Count ||
		t.Attempts < 0 || t.Created.IsZero() || t.Updated.IsZero() || !t.Expires.After(now) || t.Size != nil && *t.Size < 0 {
		return false
	}
	switch t.Status {
	case Pending, Processing, Failed, Ready:
		return true
	}
	return false
}

// Queue reuses the job and attempt budget across redispatches. A failed
// task may be retried explicitly with a new job ID and lifetime.
func (m Month) Queue(tenant, actor string, existing Task, now time.Time) (Task, bool) {
	id := m.DownloadID(tenant)
	if id == "" || m.Deletion != "" {
		return Task{}, false
	}
	t := existing
	if !t.Valid(tenant, id, now) || t.Status == Failed {
		t = Task{Tenant: tenant, Actor: actor, Download: Download{Period: m.Period, ID: id, Count: len(m.Bundles), Bytes: m.Bytes, Status: Pending, Created: now, Expires: now.Add(24 * time.Hour)}}
		for _, row := range m.Bundles {
			t.IDs = append(t.IDs, row.Bundle)
			t.Refs = append(t.Refs, row.Ref)
		}
	} else if t.Status == Ready || t.Job != "" && now.Sub(t.Updated) < 2*time.Minute {
		return t, false
	}
	if t.Job == "" {
		t.Job = token()
	}
	t.Updated = now
	return t, true
}

func (t Task) Claim(now time.Time) Task {
	if t.Attempts >= 3 {
		return t.Fail("Archive download preparation was interrupted too many times. Please retry.", now)
	}
	t.Status = Processing
	t.Execution = token()
	t.Attempts++
	t.Started, t.Updated, t.Finished, t.Error = &now, now, nil, nil
	return t
}
func (t Task) Fail(reason string, now time.Time) Task {
	t.Status, t.Error, t.Finished, t.Updated = Failed, &reason, &now, now
	return t
}
func (t Task) Complete(size int64, now time.Time) Task {
	name := "workflow-run-logs-" + t.Period.String() + ".zip"
	t.Status, t.Filename, t.Size, t.Key = Ready, &name, &size, t.ObjectKey()
	t.Updated, t.Finished, t.Error = now, &now, nil
	return t
}

func (p Period) DownloadPrefix(tenant string) string {
	if tenant == "" || !p.Valid() {
		return ""
	}
	return fmt.Sprintf("workflow-runs/downloads/v1/tenant_prefix=%s/tenant_id=%s/year=%04d/month=%02d/", strings.ToLower(tenant[:1]), tenant, p.Year, p.Month)
}
func (t Task) ObjectKey() string {
	if t.Execution == "" {
		return ""
	}
	return t.DownloadPrefix(t.Tenant) + t.ID + "/" + t.Execution + ".zip"
}

// Select older tasks by bundle ID when the cache predates shard references.
// New bundles arriving after dispatch never change a requested ZIP.
func (t Task) Select(rows []Bundle) ([]Bundle, bool) {
	if len(rows) == 0 || t.Count <= 0 || t.Count > len(rows) || len(t.IDs) != t.Count {
		return nil, false
	}
	byRef := make(map[Ref]Bundle, len(rows))
	ids := make(map[string]bool, len(t.IDs))
	for _, id := range t.IDs {
		ids[id] = true
	}
	refs := t.Refs
	for _, row := range rows {
		if row.Period != t.Period || row.Deletion != "" {
			return nil, false
		}
		byRef[row.Ref] = row
		if len(t.Refs) == 0 && ids[row.Bundle] {
			refs = append(refs, row.Ref)
		}
	}
	if len(refs) != t.Count {
		return nil, false
	}
	selected := make([]Bundle, 0, t.Count)
	for _, ref := range refs {
		row, ok := byRef[ref]
		if !ok || !ids[ref.Bundle] {
			return nil, false
		}
		delete(byRef, ref)
		selected = append(selected, row)
	}
	snapshot := Month{Period: t.Period, Bundles: selected}
	if snapshot.DownloadID(t.Tenant) != t.ID {
		return nil, false
	}
	return selected, true
}
