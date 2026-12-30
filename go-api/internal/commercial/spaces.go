package commercial

import (
	"context"
	"slices"
)

// SpacePermission is the public KnowledgeFS vocabulary. Creation is checked
// against the workspace and is never a permission on an existing space.
type SpacePermission string

const (
	SpaceRead          SpacePermission = "knowledge_space_read"
	SpaceEdit          SpacePermission = "knowledge_space_edit"
	SpaceDelete        SpacePermission = "knowledge_space_delete"
	SpaceConfigure     SpacePermission = "knowledge_space_access_config"
	SpaceWriteDocument SpacePermission = "knowledge_space_document_write"
	SpaceQuery         SpacePermission = "knowledge_space_query"
)

var spacePermissions = []SpacePermission{SpaceRead, SpaceEdit, SpaceDelete, SpaceConfigure, SpaceWriteDocument, SpaceQuery}

// SpacePermissions translates the current dataset permission keys and the
// legacy per-space vocabulary in the order exposed to the Web client.
func SpacePermissions(keys []string) []SpacePermission {
	out := make([]SpacePermission, 0, len(spacePermissions))
	for _, key := range spacePermissions {
		var point string
		switch key {
		case SpaceRead:
			point = "dataset_readonly"
		case SpaceEdit, SpaceWriteDocument:
			point = "dataset_edit"
		case SpaceDelete:
			point = "dataset_delete"
		case SpaceConfigure:
			point = "dataset_access_config"
		case SpaceQuery:
			point = "dataset_retrieval_recall"
		}
		if slices.Contains(keys, point) || slices.Contains(keys, string(key)) {
			out = append(out, key)
		}
	}
	return out
}

func (CommunityPorts) KnowledgeSpacePermissions(_ context.Context, _, _ string, ids []string) (map[string][]SpacePermission, error) {
	result := make(map[string][]SpacePermission, len(ids))
	for _, id := range ids {
		result[id] = slices.Clone(spacePermissions)
	}
	return result, nil
}
