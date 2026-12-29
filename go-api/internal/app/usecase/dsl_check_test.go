package usecase

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

func TestCheckDSLBounds(t *testing.T) {
	s := new(Service)
	const start = "app: {mode: workflow}\nworkflow: {environment_variables: "
	for _, tt := range []struct{ raw, want string }{
		{start + "[]}\n#" + strings.Repeat(" ", dsl.MaxSize), dsl.ErrSize.Error()},
		{"[]", "The DSL must be a YAML mapping"},
		{start + "[1]}", "workflow.environment_variables must be a list of mappings"},
		{start + "[{}]}", "missing name"},
		{start + "[{name: item}]}", "missing value type"},
		{start + "[{name: item, value_type: boolean}]}", "missing value"},
	} {
		if _, err := s.CheckDSL(t.Context(), domain.Scope{}, tt.raw); err == nil || err.Error() != tt.want {
			t.Fatalf("got %v, want %s", err, tt.want)
		}
	}
}
