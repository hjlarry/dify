package commercial

import (
	"slices"
	"testing"
)

func TestKnowledgeSpacePermissions(t *testing.T) {
	for _, tc := range []struct {
		keys []string
		want []SpacePermission
	}{
		{[]string{"dataset_edit", "knowledge_space_read", "dataset_edit"}, []SpacePermission{SpaceRead, SpaceEdit, SpaceWriteDocument}},
		{[]string{"knowledge_space_document_write"}, []SpacePermission{SpaceWriteDocument}},
		{[]string{"dataset_delete", "dataset_access_config", "knowledge_space_query"}, []SpacePermission{SpaceDelete, SpaceConfigure, SpaceQuery}},
		{[]string{"dataset_create_and_management", "knowledge_space_create", "read", "*", ""}, nil},
	} {
		if got := SpacePermissions(tc.keys); !slices.Equal(got, tc.want) {
			t.Errorf("%v = %v", tc.keys, got)
		}
	}
	all, err := (CommunityPorts{}).KnowledgeSpacePermissions(t.Context(), "t", "u", []string{"a", "b"})
	if err != nil || len(all["a"]) != 6 || len(all) != 2 {
		t.Fatal(all, err)
	}
	all["a"][0] = SpaceEdit
	if all["b"][0] != SpaceRead {
		t.Fatal("shared permission list")
	}
}
