package httpclient

import (
	"context"
	"encoding/json"
	"slices"
)

func (e *enterpriseClient) KnowledgeSpaceAccess(ctx context.Context, tenant, account, id string, query bool) (bool, error) {
	if !e.rbacEnabled {
		return true, nil
	}
	if tenant == "" || account == "" || id == "" {
		return false, errScope
	}
	var raw json.RawMessage
	err := e.rbac.request(ctx, "POST", "/rbac/knowledge-fs/permission-keys/batch", nil, inner(tenant, account), map[string][]string{"control_space_ids": {id}}, &raw)
	if err != nil {
		return false, err
	}
	keys, err := spaceKeys(raw, id)
	if err != nil {
		return false, err
	}
	if query {
		return slices.Contains(keys, "dataset_retrieval_recall") || slices.Contains(keys, "knowledge_space_query"), nil
	}
	return slices.Contains(keys, "dataset_readonly") || slices.Contains(keys, "knowledge_space_read"), nil
}

// Deployed RBAC versions return either an ID map or per-resource rows.
// Never apply a missing/default entry to a different control space.
func spaceKeys(data json.RawMessage, id string) ([]string, error) {
	if len(data) > 0 && data[0] == '{' {
		var envelope map[string]json.RawMessage
		if json.Unmarshal(data, &envelope) != nil {
			return nil, errResponse
		}
		data = nil
		for _, key := range []string{"permissions", "data", "items", "datasets"} {
			if raw := envelope[key]; len(raw) > 0 && string(raw) != "null" {
				data = raw
				break
			}
		}
	}
	if len(data) == 0 {
		return nil, errResponse
	}
	if data[0] == '{' {
		var keys map[string][]string
		if json.Unmarshal(data, &keys) != nil {
			return nil, errResponse
		}
		return keys[id], nil
	}
	var rows []struct {
		Resource string   `json:"resource_id"`
		Control  string   `json:"control_space_id"`
		Keys     []string `json:"permission_keys"`
	}
	if json.Unmarshal(data, &rows) != nil {
		return nil, errResponse
	}
	var result []string
	seen := false
	for _, row := range rows {
		if row.Control != "" && row.Resource != "" && row.Control != row.Resource {
			return nil, errResponse
		}
		if row.Control == id || row.Resource == id {
			if seen {
				return nil, errResponse
			}
			seen = true
			result = row.Keys
		}
	}
	return result, nil
}
