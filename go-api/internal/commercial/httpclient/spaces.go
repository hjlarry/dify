package httpclient

import (
	"context"
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"slices"
)

func (e *enterpriseClient) KnowledgeSpaceAccess(ctx context.Context, tenant, account, id string, query bool) (bool, error) {
	permissions, err := e.KnowledgeSpaceBatch(ctx, tenant, account, []string{id}, query)
	return permissions[id], err
}

func (e *enterpriseClient) KnowledgeSpaceBatch(ctx context.Context, tenant, account string, ids []string, query bool) (map[string]bool, error) {
	keys, err := e.KnowledgeSpacePermissions(ctx, tenant, account, ids)
	if err != nil {
		return nil, err
	}
	point := commercial.SpaceRead
	if query {
		point = commercial.SpaceQuery
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = slices.Contains(keys[id], point)
	}
	return allowed, nil
}

func (e *enterpriseClient) KnowledgeSpacePermissions(ctx context.Context, tenant, account string, ids []string) (map[string][]commercial.SpacePermission, error) {
	if !e.rbacEnabled {
		return (commercial.CommunityPorts{}).KnowledgeSpacePermissions(ctx, tenant, account, ids)
	}
	allowed := make(map[string][]commercial.SpacePermission, len(ids))
	if tenant == "" || account == "" || slices.Contains(ids, "") {
		return nil, errScope
	}
	for batch := range slices.Chunk(ids, 500) {
		var raw json.RawMessage
		err := e.rbac.request(ctx, "POST", "/rbac/knowledge-fs/permission-keys/batch", nil, inner(tenant, account), map[string][]string{"control_space_ids": batch}, &raw)
		if err != nil {
			return nil, err
		}
		keys, err := spaceKeys(raw)
		if err != nil {
			return nil, err
		}
		for _, id := range batch {
			allowed[id] = commercial.SpacePermissions(keys[id])
		}
	}
	return allowed, nil
}

// Deployed RBAC versions return either an ID map or per-resource rows.
// Never apply a missing/default entry to a different control space.
func spaceKeys(data json.RawMessage) (map[string][]string, error) {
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
		return keys, nil
	}
	var rows []struct {
		Resource string   `json:"resource_id"`
		Control  string   `json:"control_space_id"`
		Keys     []string `json:"permission_keys"`
	}
	if json.Unmarshal(data, &rows) != nil {
		return nil, errResponse
	}
	result := make(map[string][]string, len(rows))
	for _, row := range rows {
		if row.Control != "" && row.Resource != "" && row.Control != row.Resource {
			return nil, errResponse
		}
		id := row.Control
		if id == "" {
			id = row.Resource
		}
		if id == "" {
			continue
		}
		if _, duplicate := result[id]; duplicate {
			return nil, errResponse
		}
		result[id] = row.Keys
	}
	return result, nil
}
