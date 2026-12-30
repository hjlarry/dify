package domain

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLogExportLifecycle(t *testing.T) {
	now := time.Unix(1765400000, 880000000)
	sc := Scope{Tenant: "tenant", Account: "me"}
	labels := []ExportLabel{{"x", "end-user", "old"}, {"x", "account", "admin"}, {"other", "account", "discard"}, {"x", "end-user", "visitor"}}
	f := ExportFilters{Users: []string{"x"}, Accounts: []string{"x"}}
	rows := int64(19)
	task := NewExportTask(sc, "workflow", "app", f, labels, &rows, now)
	task.ID = "3e376458-eb8a-4697-a882-e57cdcfa2e27"
	if task.Expires != nil || task.Status != "pending" || !reflect.DeepEqual(task.Labels, []ExportLabel{labels[3], labels[1]}) {
		t.Fatal(task)
	}
	if _, err := task.Cancel("other", now); !errors.Is(err, ErrExportMissing) {
		t.Fatal(err)
	}
	canceled, err := task.Cancel(sc.Account, now)
	if err != nil || canceled.Status != "canceled" || !canceled.Expires.Equal(now.Add(24*time.Hour)) {
		t.Fatal(canceled, err)
	}
	if twice, err := canceled.Cancel(sc.Account, now.Add(time.Minute)); err != nil || !twice.Expires.Equal(*canceled.Expires) {
		t.Fatal(twice, err)
	}
	if _, err := canceled.Claim("private", now); !errors.Is(err, ErrExportLease) {
		t.Fatal(err)
	}
	active := task
	for n := 1; n <= 3; n++ {
		active, err = active.Claim("private", now)
		if err != nil || active.Status != "processing" || active.Attempt != n || active.Progress.Stage != "preparing" {
			t.Fatal(n, active, err)
		}
		if _, err = active.Cancel(sc.Account, now); !errors.Is(err, ErrExportCancel) {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(active)
		if strings.Contains(string(raw), "private") {
			t.Fatal("lease was serialized")
		}
	}
	failed, err := active.Claim("next", now)
	if err != nil || failed.Status != "failed" || failed.Attempt != 3 || failed.Progress != nil || failed.Token != "" {
		t.Fatal(failed, err)
	}
	if _, err = failed.Retry("other", now); !errors.Is(err, ErrExportMissing) {
		t.Fatal(err)
	}
	retry, err := failed.Retry(sc.Account, now)
	if err != nil || retry.ID != "5a67c8de-0305-50c8-ab01-62f98edf04a7" || retry.Attempt != 0 || !reflect.DeepEqual(task.Labels, retry.Labels) || *retry.Estimated != rows {
		t.Fatal(err, retry)
	}
	active.Progress = &ExportProgress{Stage: "uploading", Rows: 14}
	ready, err := active.Finish(true, now)
	if err != nil || ready.Token != "" || ready.Progress.Rows != 14 || ready.Status != "ready" {
		t.Fatal(ready, err)
	}
	key, ttl, err := ready.Download(now)
	if err != nil || key != "workflow-log-exports/tenant/app/"+task.ID+"/3.csv" || ttl != 7*24*time.Hour {
		t.Fatal(key, ttl, err)
	}
	if _, _, err = ready.Download(ready.Expires.Add(-950 * time.Millisecond)); !errors.Is(err, ErrExportMissing) {
		t.Fatal(err)
	}
	ready.Target = "changed"
	if _, _, err = ready.Download(now); !errors.Is(err, ErrExportFile) {
		t.Fatal(err)
	}
}
