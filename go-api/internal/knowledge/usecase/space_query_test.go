package usecase

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestProductQuery(t *testing.T) {
	for _, tc := range []struct {
		schema string
		raw    domain.Object
		want   map[string]string
	}{
		{"SourceConnectionListQuery", domain.Object{}, map[string]string{"limit": "50"}},
		{"SourceListQuery", domain.Object{"cursor": "next", "limit": "150"}, map[string]string{"cursor": "next", "limit": "150"}},
		{"SourceFilesQuery", domain.Object{"max_keys": "002.0", "prefix": "", "continuationToken": "x"}, map[string]string{"maxKeys": "2", "prefix": "", "continuationToken": "x"}},
		{"SourcePagesQuery", domain.Object{"parentId": "root", "view": "tree"}, map[string]string{"limit": "50", "parentId": "root", "view": "tree"}},
		{"SourceWorkflowListQuery", domain.Object{"sourceId": "s"}, map[string]string{"limit": "50", "sourceId": "s"}},
	} {
		got, err := ProductQuery(tc.schema, tc.raw)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatal(tc.schema, got, err)
		}
	}
	for raw, want := range map[string]string{"-1": "greater_than_equal", "0": "greater_than_equal", "101": "less_than_equal", "text": "int_parsing"} {
		_, err := ProductQuery("CursorQuery", domain.Object{"limit": raw})
		var failed *domain.ProductFailure
		if !errors.As(err, &failed) || len(failed.Violations) != 1 || failed.Violations[0]["type"] != want {
			t.Fatalf("got %v, expected %s for %q", err, want, raw)
		}
	}
	_, err := ProductQuery("SourcePagesQuery", domain.Object{"parentId": "", "view": "wrong", "x": "sensitive", "cursor": strings.Repeat("x", 4097)})
	var failed *domain.ProductFailure
	if !errors.As(err, &failed) || len(failed.Violations) != 4 {
		t.Fatal(err)
	}
	for i, c := range []string{"string_too_long", "string_too_short", "literal_error", "extra_forbidden"} {
		if failed.Violations[i]["type"] != c {
			t.Fatal(failed.Violations)
		}
	}
}

func TestProductTaskCount(t *testing.T) {
	id := "a0123456-1234-1234-1234-a12345678901"
	for _, n := range []int{0, 1, 2, 99, 100, 101} {
		ids := strings.TrimSuffix(strings.Repeat(id+",", n), ",")
		got, err := ProductQuery("BackgroundTaskListQuery", domain.Object{"task_ids": ids})
		if (err == nil) != (n > 0 && n <= 100) || err == nil && got["task_ids"] != ids {
			t.Fatal(n, err)
		}
	}
	for _, bad := range []string{id + ",", id + ", " + id, strings.Replace(id, "a", "g", 1)} {
		if _, err := ProductQuery("BackgroundTaskListQuery", domain.Object{"task_ids": bad}); err == nil {
			t.Fatal(bad)
		}
	}
}
