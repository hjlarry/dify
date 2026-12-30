package adapter

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/icholy/digest"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type tidbCloud struct {
	vectorHTTP
	region, project string
	monthly         int
}

func NewTiDBCloud(base, public, private, project, region string, monthly int) domain.TiDBClusters {
	if project == "" || region == "" || monthly < 0 {
		return nil
	}
	h, ok := tidbAPI(base, public, private)
	if !ok {
		return nil
	}
	return &tidbCloud{h, region, project, monthly}
}

func tidbAPI(base, public, private string) (vectorHTTP, bool) {
	if public == "" || private == "" {
		return vectorHTTP{}, false
	}
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: base}, "", 30*time.Second)
	if err != nil {
		return vectorHTTP{}, false
	}
	h.client.Transport = &digest.Transport{Username: public, Password: private}
	return h, true
}

var clusterID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)
var clusterHost = regexp.MustCompile(`^[A-Za-z0-9][-A-Za-z0-9.]*[A-Za-z0-9]$`)

func (c *tidbCloud) Create(ctx context.Context, name, password string) (string, error) {
	body := fields{"displayName": name, "region": fields{"name": c.region}, "labels": fields{"tidb.cloud/project": c.project},
		"spendingLimit": fields{"monthly": c.monthly}, "rootPassword": password}
	var result struct {
		ID string `json:"clusterId"`
	}
	if err := c.request(ctx, "POST", "/clusters", body, &result); err != nil || !clusterID.MatchString(result.ID) {
		return "", domain.ErrVectorRoute
	}
	return result.ID, nil
}

func (c *tidbCloud) Ready(ctx context.Context, id string) (string, string, error) {
	if !clusterID.MatchString(id) {
		return "", "", domain.ErrVectorRoute
	}
	var state struct {
		State     string `json:"state"`
		Prefix    string `json:"userPrefix"`
		Endpoints struct {
			Public struct {
				Host string `json:"host"`
			} `json:"public"`
		} `json:"endpoints"`
	}
	err := c.request(ctx, "GET", "/clusters/"+id, nil, &state)
	host := state.Endpoints.Public.Host
	if err != nil || state.State != "ACTIVE" || state.Prefix == "" || !clusterHost.MatchString(host) || strings.Contains(host, "..") {
		return "", "", domain.ErrVectorPending
	}
	return state.Prefix + ".root", "https://qdrant-" + host, nil
}

// An active binding may predate the current provisioning configuration.
// Reading its SQL coordinates requires only the Cloud API credentials.
func NewTiDBSQL(base, public, private string) func(context.Context, string) (string, int, error) {
	api, ok := tidbAPI(base, public, private)
	if !ok {
		return nil
	}
	return func(ctx context.Context, id string) (string, int, error) {
		if !clusterID.MatchString(id) {
			return "", 0, domain.ErrVectorRoute
		}
		var info struct {
			Endpoints struct {
				Public struct {
					Host string
					Port json.Number
				}
			}
		}
		err := api.request(ctx, "GET", "/clusters/"+id, nil, &info)
		host := info.Endpoints.Public.Host
		port, parseErr := info.Endpoints.Public.Port.Int64()
		if err != nil || parseErr != nil || port < 1 || port > 65535 || !clusterHost.MatchString(host) || strings.Contains(host, "..") {
			return "", 0, domain.ErrVectorRoute
		}
		return host, int(port), nil
	}
}
