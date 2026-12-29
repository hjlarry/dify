package adapter

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestTemporaryPlanInterop(t *testing.T) {
	const tenant = "11111111-0000-4000-8000-000000000000"
	const launch = "22222222-0000-4000-8000-000000000000"
	const version = "33333333-0000-4000-8000-000000000000"
	// Python cryptography AESSIV, matching adapters.agent_call_temporary_plan.
	const expected = "WMPRBjVaklXzN8v2BQdUKZjKAC93slp_X-UNqLQYSPWT_KydeWIMsUWEVLOgtHjVjlSEtSnYr4OO4FhBBLxPsUP4G5ZPBJvRAGrqL4Y14vaDsrtcuFA="
	v := domain.TemporaryPlan{Kind: "snapshot", Snapshot: version, Data: map[string]any{"tools": []any{}, "model": map[string]any{"temperature": json.Number("0.1"), "name": "图文"}, "skills": nil}}
	sealed, err := SealTemporaryPlan("plan-test", tenant, launch, v)
	if err != nil || sealed.Data["sealed"] != expected || len(sealed.Data) != 1 || len(v.Data) != 3 {
		t.Fatal("wire capture mismatch", err)
	}
	opened, err := OpenTemporaryPlan("plan-test", tenant, launch, *sealed)
	if err != nil || opened["model"].(map[string]any)["temperature"] != json.Number("0.1") {
		t.Fatal(err)
	}
	for _, what := range []string{"tenant", "source", "pin", "kind", "key", "modified", "short", "cleartext"} {
		copy := *sealed
		key, owner, source := "plan-test", tenant, launch
		switch what {
		case "tenant":
			owner = version
		case "source":
			source = version
		case "pin":
			copy.Snapshot = tenant
		case "kind":
			copy.Kind = "draft"
		case "key":
			key = "different"
		case "modified":
			copy.Data = map[string]any{"sealed": "A" + expected[1:]}
		case "short":
			copy.Data = map[string]any{"sealed": "AAAA"}
		case "cleartext":
			copy = v
		}
		if _, err := OpenTemporaryPlan(key, owner, source, copy); !errors.Is(err, domain.ErrCallCapture) {
			t.Fatal(what, err)
		}
	}
}
