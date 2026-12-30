package domain

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestProductContracts(t *testing.T) {
	if len(productOperations) != 131 {
		t.Fatal("release inventory changed")
	}
	for name, op := range productOperations {
		for _, ch := range []string{"interactive", "service", "workflow", "agent"} {
			a := SpaceAccess{Product: true, SpacePrincipal: SpacePrincipal{Caller: Caller{Tenant: uuid.NewString(), User: uuid.NewString(), Role: "account"}, Channel: ch}, Operation: name, Control: uuid.NewString()}
			if ch == "service" {
				a.Role = "dataset"
			}
			if op.Resource != "namespace" && op.Resource != "knowledge_space" {
				a.Resource = "item-1"
			}
			policy, err := a.Policy()
			if !slices.Contains(op.Callers, ch) || name == "batchSpaceSummaries" {
				if err == nil || a.Valid() {
					t.Fatal(name, ch)
				}
				continue
			}
			if err != nil || !a.Valid() || policy.Operation != op.Operation || policy.Action != op.Action || policy.Permission != op.Permission || policy.ResourceType != op.Resource || policy.Query() != (op.Permission == commercial.SpaceQuery || name == "createQualityReplay" || name == "matchGoldenQuestionEvidence") {
				t.Fatal(name, ch, policy, err)
			}
			for _, corrupt := range []func(*SpaceAccess){
				func(a *SpaceAccess) { a.App = uuid.NewString() }, func(a *SpaceAccess) { a.Role = "end-user" }, func(a *SpaceAccess) { a.SourceApp = uuid.NewString() }, func(a *SpaceAccess) { a.Workflow = uuid.NewString() },
				func(a *SpaceAccess) { a.OpenFiles = true }, func(a *SpaceAccess) { a.Batch = []string{a.Control} }, func(a *SpaceAccess) { a.Connection = uuid.NewString() }, func(a *SpaceAccess) { a.Control = "namespace:" + uuid.NewString() }, func(a *SpaceAccess) { a.Resource = "../x" }, func(a *SpaceAccess) { a.Operation = "unknown" },
			} {
				other := a
				corrupt(&other)
				if other.Valid() {
					t.Fatal(name, ch, "invalid combination accepted")
				}
			}
		}
	}
}
