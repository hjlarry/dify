package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceOperationQueues(t *testing.T) {
	ops := domain.SpaceOperations()
	for _, r := range inventory(t, "schedules") {
		op, ok := strings.CutPrefix(r[0], "knowledge_fs_background_")
		if !ok {
			continue
		}
		var spec struct {
			Kwargs  struct{ Operation string }
			Options struct {
				Queue   string
				Expires int
			}
		}
		if json.Unmarshal([]byte(r[3]), &spec) != nil || r[1] != "tasks.knowledge_fs_background_tasks.execute_operation" || r[2] != "0:00:05" || spec.Kwargs.Operation != op || spec.Options.Expires != 30 || spec.Options.Queue == "" || ops[op] != spec.Options.Queue {
			t.Fatal(op, spec)
		}
		delete(ops, op)
	}
	if len(ops) != 0 {
		t.Fatal("unrecognized maintenance operations", ops)
	}
}
