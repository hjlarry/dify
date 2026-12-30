package domain

import (
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
)

var (
	ErrExportMissing  = errors.New("log export task not found")
	ErrExportBusy     = errors.New("another export is active")
	ErrExportCancel   = errors.New("log export is already running or complete")
	ErrExportNotReady = errors.New("log export not ready")
	ErrExportFile     = errors.New("log export file missing")
	ErrExportLease    = errors.New("log export lease lost")
)

type ExportLabel struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Label  string `json:"label"`
}

type ExportFilters struct {
	Keyword, Status          *string
	Start, End               *time.Time
	Sort, Annotation         string
	Users, Accounts, Sources []string
}

// The last submitted label wins without changing the position of its ID.
// Never persist a display label for an identity outside the captured filter.
func (f ExportFilters) Selected(labels []ExportLabel) []ExportLabel {
	type key struct{ source, id string }
	selected := map[key]int{}
	for source, ids := range map[string][]string{"end-user": f.Users, "account": f.Accounts} {
		for _, id := range ids {
			selected[key{source, id}] = -1
		}
	}
	out := []ExportLabel{}
	for _, l := range labels {
		k := key{l.Source, l.ID}
		i, ok := selected[k]
		if !ok {
			continue
		}
		if i < 0 {
			selected[k] = len(out)
			out = append(out, l)
		} else {
			out[i] = l
		}
	}
	return out
}

type ExportProgress struct {
	Stage string `json:"stage"`
	Rows  int64  `json:"rows_written"`
}

type ExportTask struct {
	Kind      string          `json:"-"`
	ID        string          `json:"task_id"`
	Tenant    string          `json:"tenant_id"`
	Target    string          `json:"app_id"`
	Account   string          `json:"requested_by"`
	Filters   ExportFilters   `json:"-"`
	Created   time.Time       `json:"created_at"`
	Expires   *time.Time      `json:"expires_at"`
	Labels    []ExportLabel   `json:"identity_labels"`
	Estimated *int64          `json:"estimated_rows,omitempty"`
	Status    string          `json:"status"`
	Storage   *string         `json:"storage_key"`
	Progress  *ExportProgress `json:"progress,omitempty"`
	Attempt   int             `json:"attempt"`
	Token     string          `json:"-"`
}

func NewExportTask(sc Scope, kind, target string, f ExportFilters, labels []ExportLabel, estimate *int64, now time.Time) ExportTask {
	return ExportTask{Kind: kind, ID: uuid.NewString(), Tenant: sc.Tenant, Target: target, Account: sc.Account, Filters: f, Created: now.UTC(), Labels: f.Selected(labels), Estimated: estimate, Status: "pending"}
}

func (t ExportTask) Retry(account string, now time.Time) (ExportTask, error) {
	id, err := uuid.Parse(t.ID)
	if err != nil || account != t.Account || t.Status != "failed" || !t.Live(now) {
		return ExportTask{}, ErrExportMissing
	}
	next := NewExportTask(Scope{Tenant: t.Tenant, Account: t.Account}, t.Kind, t.Target, t.Filters, t.Labels, t.Estimated, now)
	next.ID = uuid.NewSHA1(id, []byte("log-export-retry")).String()
	return next, nil
}

func (t ExportTask) Live(now time.Time) bool {
	if t.Expires != nil {
		return t.Expires.After(now)
	}
	return t.Status == "pending" || t.Status == "processing"
}

func (t ExportTask) ObjectKey() string {
	return t.Kind + "-log-exports/" + t.Tenant + "/" + t.Target + "/" + t.ID + "/" + strconv.Itoa(t.Attempt) + ".csv"
}

func (t ExportTask) Download(now time.Time) (string, time.Duration, error) {
	if t.Status != "ready" || t.Storage == nil || *t.Storage == "" || t.Expires == nil {
		return "", 0, ErrExportNotReady
	}
	remaining := t.Expires.Sub(now).Truncate(time.Second)
	if remaining < time.Second {
		return "", 0, ErrExportMissing
	}
	if *t.Storage != t.ObjectKey() {
		return "", 0, ErrExportFile
	}
	return *t.Storage, remaining, nil
}

func (t ExportTask) Claim(token string, now time.Time) (ExportTask, error) {
	if !t.Live(now) || t.Status != "pending" && t.Status != "processing" || token == "" {
		return ExportTask{}, ErrExportLease
	}
	if t.Attempt >= 3 {
		return t.terminal("failed", now), nil
	}
	t.Status, t.Token = "processing", token
	t.Attempt++
	t.Progress = &ExportProgress{Stage: "preparing"}
	return t, nil
}

func (t ExportTask) Cancel(account string, now time.Time) (ExportTask, error) {
	if t.Account != account || !t.Live(now) {
		return ExportTask{}, ErrExportMissing
	}
	if t.Status == "canceled" {
		return t, nil
	}
	if t.Status != "pending" {
		return ExportTask{}, ErrExportCancel
	}
	return t.terminal("canceled", now), nil
}

func (t ExportTask) Finish(ready bool, now time.Time) (ExportTask, error) {
	if t.Status != "processing" || t.Token == "" || !t.Live(now) {
		return ExportTask{}, ErrExportLease
	}
	if ready {
		return t.terminal("ready", now), nil
	}
	return t.terminal("failed", now), nil
}

func (t ExportTask) terminal(status string, now time.Time) ExportTask {
	t.Status, t.Token, t.Storage = status, "", nil
	ttl := 24 * time.Hour
	if status == "ready" {
		key := t.ObjectKey()
		t.Storage = &key
		ttl *= 7
	} else {
		t.Progress = nil
	}
	expiry := now.UTC().Add(ttl)
	t.Expires = &expiry
	return t
}

// Workflow filters historically store naive UTC and expose the double
// underscore aliases to the Console. Other families use timezone-aware UTC.
func (f ExportFilters) Values(kind string, console bool) View {
	out := View{"end_user_ids": append([]string{}, f.Users...), "account_ids": append([]string{}, f.Accounts...)}
	switch kind {
	case "workflow":
		out["keyword"], out["status"] = f.Keyword, f.Status
		if console {
			out["created_at__after"], out["created_at__before"] = f.Start, f.End
		} else {
			stamp := func(t *time.Time) any {
				if t == nil {
					return nil
				}
				return t.UTC().Format("2006-01-02T15:04:05.999999")
			}
			out["created_at_after"], out["created_at_before"] = stamp(f.Start), stamp(f.End)
		}
	case "conversation":
		out["start"], out["end"] = f.Start, f.End
		out["keyword"], out["annotation_status"], out["sort_by"] = f.Keyword, f.Annotation, f.Sort
	case "agent":
		out["start"], out["end"] = f.Start, f.End
		out["sources"] = append([]string{}, f.Sources...)
	}
	return out
}
