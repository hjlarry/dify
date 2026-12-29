package adapter

import (
	"context"
	"errors"
	"testing"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func localTools() ToolProviders {
	owner := domain.RunOwner{Tenant: "tenant", App: "app", User: "user", Role: "account", Workflow: "wf", Run: "run", Mode: "workflow"}
	return ToolProviders{Builtin: usecase.BuiltinTools{Owner: owner}}
}

func TestTimeTransitions(t *testing.T) {
	// Captured from the localtime_to_timestamp and timezone_conversion
	// implementations in the pinned release, including the skipped day in Apia.
	for _, tc := range []struct{ zone, wall, utc, seconds string }{
		{"America/New_York", "2024-11-03 01:30:00", "2024-11-03 06:30:00", "1730615400"},
		{"America/New_York", "2024-03-10 02:30:00", "2024-03-10 07:30:00", "1710055800"},
		{"Australia/Lord_Howe", "2024-10-06 02:15:00", "2024-10-05 15:45:00", "1728143100"},
		{"Pacific/Apia", "2011-12-30 13:15:31", "2011-12-30 23:15:31", "1325286931"},
		{"Asia/Shanghai", "2024-01-02 21:00:00", "2024-01-02 13:00:00", "1704200400"},
	} {
		ts, err := timeTool("localtime_to_timestamp", engine.Fields{"localtime": tc.wall, "timezone": tc.zone}, time.Time{})
		if err != nil || ts != tc.seconds {
			t.Error(tc, ts, err)
		}
		utc, err := timeTool("timezone_conversion", engine.Fields{"current_time": tc.wall, "current_timezone": tc.zone, "target_timezone": "UTC"}, time.Time{})
		if err != nil || utc != tc.utc {
			t.Error(tc, utc, err)
		}
		result, err := timeTool("timestamp_to_localtime", engine.Fields{"timestamp": ts, "timezone": "UTC"}, time.Time{})
		if err != nil || result != tc.utc {
			t.Error(tc, result, err)
		}
	}
}

func TestBundledTimeTool(t *testing.T) {
	now := time.Date(2024, 1, 7, 9, 8, 6, 123456000, time.UTC)
	for _, tc := range []struct {
		name string
		args engine.Fields
		want string
	}{
		{"current_time", engine.Fields{"timezone": "Asia/Kathmandu", "format": "2006: %A %-d %b %F %R %z %:z %f %%"}, "2006: Sunday 7 Jan 2024-01-07 14:53 +0545 +05:45 123456 %"},
		{"current_time", engine.Fields{"format": "%Y-%j %W/%U %G/%V %u/%w %c"}, "2024-007 01/01 2024/01 7/0 Sun Jan  7 09:08:06 2024"},
		{"current_time", nil, "2024-01-07 09:08:06 UTC"},
		{"current_time", engine.Fields{"timezone": "Moon/Base"}, "Invalid timezone: Moon/Base"},
		{"timestamp_to_localtime", engine.Fields{"timestamp": -1}, "1970-01-01 07:59:59"},
		{"weekday", engine.Fields{"year": 2024, "month": 2, "day": 29}, "February 29, 2024 is Thursday."},
		{"weekday", engine.Fields{"year": 2023, "month": 2, "day": 29}, "Invalid date: Year 2023, Month 2, Day 29."},
	} {
		got, err := timeTool(tc.name, tc.args, now)
		if err != nil || tc.want != got {
			t.Error(tc, got, err)
		}
	}
	tools := localTools()
	spec := nodes.ToolSpec{Provider: "builtin", ID: "time", Name: "localtime_to_timestamp"}
	b, err := tools.Resolve(t.Context(), spec)
	if err != nil || b.Plugin != nil || !b.Parameters["localtime"].Required || b.Parameters["timezone"].Default != "Asia/Shanghai" {
		t.Fatal(b.Parameters, err)
	}
	for _, p := range []engine.Fields{{"localtime": "bad"}, {"localtime": "2024-01-02 12:00:00", "timezone": "Invalid/Zone"}} {
		_, err = b.Invoke(t.Context(), p, nil)
		var node *engine.NodeError
		if !errors.As(err, &node) || node.Type != "ToolInvokeError" {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Invoke(cancelled, nil, func(provider.ToolMessage) error { t.Fatal("sent after cancellation"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	spec.Credential = "unrelated"
	if _, err := tools.Resolve(t.Context(), spec); !errors.Is(err, provider.ErrInvalid) {
		t.Fatal(err)
	}
}
