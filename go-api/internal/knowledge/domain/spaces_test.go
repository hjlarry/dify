package domain

import "testing"

func TestSpaceFilterAliases(t *testing.T) {
	got, err := SpaceFilters(Object{"created_after": "2025-09-01", "documentTypes": []any{"text"}, "tags": nil})
	if err != nil || len(got) != 2 || got["createdAfter"] != "2025-09-01" || got["documentTypes"] == nil {
		t.Fatal(got, err)
	}
	for _, bad := range []Object{{"unknown": true}, {"node_kinds": nil, "nodeKinds": []any{"section"}}} {
		if _, err := SpaceFilters(bad); err == nil {
			t.Fatal("ambiguous filter", bad)
		}
	}
}
