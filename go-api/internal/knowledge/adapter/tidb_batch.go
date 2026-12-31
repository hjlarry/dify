package adapter

import (
	"context"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type clusterState struct {
	ID        string `json:"clusterId"`
	Name      string `json:"displayName"`
	State     string `json:"state"`
	Prefix    string `json:"userPrefix"`
	Endpoints struct {
		Public struct {
			Host string `json:"host"`
		} `json:"public"`
	} `json:"endpoints"`
}

func (v clusterState) endpoint() string {
	host := v.Endpoints.Public.Host
	if !clusterHost.MatchString(host) || strings.Contains(host, "..") {
		return ""
	}
	return "https://qdrant-" + host
}

func clusterEndpoint(ctx context.Context, h vectorHTTP, id string) string {
	var state clusterState
	if h.request(ctx, "GET", "/clusters/"+id, nil, &state) != nil || state.ID != "" && state.ID != id {
		return ""
	}
	return state.endpoint()
}

// A batch has no positional contract. Correlate only display names from
// this request. Never put a root password in a shared cache.
func (c *tidbCloud) CreateBatch(ctx context.Context, batch []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
	if len(batch) == 0 || len(batch) > domain.TiDBBatchSize {
		return nil, domain.ErrVectorRoute
	}
	byName := make(map[string]domain.IdleTiDB, len(batch))
	requests := make([]fields, 0, len(batch))
	for _, b := range batch {
		if _, exists := byName[b.Name]; exists || b.Name == "" || b.Password == "" {
			return nil, domain.ErrVectorRoute
		}
		byName[b.Name] = b
		requests = append(requests, fields{"cluster": c.spec(b.Name, b.Password)})
	}
	var result struct {
		Clusters []clusterState `json:"clusters"`
	}
	if err := c.request(ctx, "POST", "/clusters:batchCreate", fields{"requests": requests}, &result); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]domain.IdleTiDB, 0, len(result.Clusters))
	for _, v := range result.Clusters {
		b, ok := byName[v.Name]
		if !ok || !clusterID.MatchString(v.ID) || seen[v.ID] {
			return nil, domain.ErrVectorRoute
		}
		delete(byName, v.Name)
		seen[v.ID] = true
		b.ClusterID = v.ID
		b.Password = ""
		b.Endpoint = v.endpoint()
		out = append(out, b)
	}
	for i, b := range out {
		if b.Endpoint == "" {
			out[i].Endpoint = clusterEndpoint(ctx, c.vectorHTTP, b.ClusterID)
		}
	}
	if len(byName) > 0 {
		return out, domain.ErrVectorRoute
	}
	return out, nil
}

// Status polling can continue on installations without creation rights.
func NewTiDBStatus(base, public, private string) domain.TiDBStatus {
	h, ok := tidbAPI(base, public, private)
	if !ok {
		return nil
	}
	return func(ctx context.Context, batch []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
		if len(batch) == 0 || len(batch) > domain.TiDBBatchSize {
			return nil, domain.ErrVectorRoute
		}
		params := url.Values{"view": {"BASIC"}}
		byID := make(map[string]domain.IdleTiDB, len(batch))
		for _, b := range batch {
			if _, exists := byID[b.ClusterID]; exists || !clusterID.MatchString(b.ClusterID) {
				return nil, domain.ErrVectorRoute
			}
			byID[b.ClusterID] = b
			params.Add("clusterIds", b.ClusterID)
		}
		var result struct {
			Clusters []clusterState `json:"clusters"`
		}
		if err := h.request(ctx, "GET", "/clusters:batchGet?"+params.Encode(), nil, &result); err != nil {
			return nil, err
		}
		if result.Clusters == nil {
			return nil, domain.ErrVectorRoute
		}
		var updates []domain.IdleTiDB
		for _, v := range result.Clusters {
			b, ok := byID[v.ID]
			if !ok {
				return nil, domain.ErrVectorRoute
			}
			delete(byID, v.ID)
			if v.State != "ACTIVE" || v.Prefix == "" {
				continue
			}
			b.Account = v.Prefix + ".root"
			if b.Endpoint == "" {
				b.Endpoint = v.endpoint()
			}
			if b.Endpoint == "" {
				b.Endpoint = clusterEndpoint(ctx, h, v.ID)
			}
			updates = append(updates, b)
		}
		return updates, nil
	}
}
