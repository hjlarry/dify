package main

import (
	"slices"
	"testing"
)

func TestMigrationIndexes(t *testing.T) {
	values := []string{"x", "y", "z"}
	for raw, want := range map[string][]string{"ALL": values, "2,1,, 2 ": {"y", "x"}, "": nil} {
		got, err := migrationIndexes(raw, values)
		if err != nil || !slices.Equal(got, want) {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []string{"0", "-1", "4", "a", "2,all"} {
		if got, err := migrationIndexes(raw, values); err == nil {
			t.Fatal(raw, got)
		}
	}
}
