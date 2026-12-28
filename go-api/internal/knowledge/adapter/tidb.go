package adapter

import (
	"context"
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
	if public == "" || private == "" || project == "" || region == "" || monthly < 0 {
		return nil
	}
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: base}, "", 30*time.Second)
	if err != nil {
		return nil
	}
	h.client.Transport = &digest.Transport{Username: public, Password: private}
	return &tidbCloud{h, region, project, monthly}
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
