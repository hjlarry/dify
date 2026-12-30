package transport_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestTourAdmission(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	const path = "/console/api/onboarding/step-by-step-tour/state"
	f.expect("GET", path, "", nil, 401)
	f.expect("PATCH", path, `{"action":"skip"}`, nil, 401)
	for _, bad := range []string{`null`, `{}`, `{"action":"skip","skipped":true}`, `{"Action":"skip"}`, `{"action":"skip","task_id":"home"}`, `{"action":"complete_task"}`, `{"action":"uncomplete_task","task_id":"wrong"}`, `{"action":"skip","account_id":null}`, `{"action":"skip"} {}`} {
		f.expect("PATCH", path, bad, jar, 422)
	}
	get := func() map[string]any { return payload(f.expect("GET", path, "", jar, 200)) }
	patch := func(body string) map[string]any { return payload(f.expect("PATCH", path, body, jar, 200)) }
	empty := map[string]any{"skipped": false, "first_workspace_id": nil, "updated_at": nil, "completed_task_ids": []any{}, "manually_enabled_workspace_ids": []any{}, "manually_disabled_workspace_ids": []any{}}
	if v := get(); !reflect.DeepEqual(v, empty) {
		t.Fatal(v)
	}
	t.Setenv("STEP_BY_STEP_TOUR_ROLLOUT_STARTED_AT", "2021-01-01T08:00:00+08:00")
	f.auth.Config.TourStartedAt = config.LoadFromEnv().TourStartedAt
	if start := f.auth.Config.TourStartedAt; start == nil || start.UTC().Format(time.RFC3339) != "2021-01-01T00:00:00Z" {
		t.Fatal(start)
	}
	if v := get(); !reflect.DeepEqual(v, empty) {
		t.Fatal(v)
	}
	const manual = `{"action":"disable_current_workspace"}`
	v := patch(manual)
	if v["updated_at"] == nil || v["first_workspace_id"] != nil || !reflect.DeepEqual(v["manually_disabled_workspace_ids"], []any{who["tenant"]}) || !reflect.DeepEqual(patch(manual), v) {
		t.Fatal(v)
	}
	f.auth.Config.Tour = true
	if v = get(); v["first_workspace_id"] != who["tenant"] || !reflect.DeepEqual(v["manually_disabled_workspace_ids"], []any{who["tenant"]}) {
		t.Fatal(v)
	}
	if v = patch(`{"action":"skip","task_id":null}`); v["skipped"] != true {
		t.Fatal(v)
	}
	if v = patch(`{"action":"enable_current_workspace"}`); v["skipped"] != false || !reflect.DeepEqual(v["manually_enabled_workspace_ids"], []any{who["tenant"]}) || !reflect.DeepEqual(v["manually_disabled_workspace_ids"], []any{}) {
		t.Fatal(v)
	}
	if v = patch(`{"action":"complete_task","task_id":"home"}`); !reflect.DeepEqual(v["completed_task_ids"], []any{"home"}) {
		t.Fatal(v)
	}
	if v = patch(`{"action":"uncomplete_task","task_id":"home"}`); !reflect.DeepEqual(v["completed_task_ids"], []any{}) {
		t.Fatal(v)
	}
	f.auth.Config.Tour = false
	if !reflect.DeepEqual(get(), v) {
		t.Fatal("disabling rollout lost state")
	}
}
