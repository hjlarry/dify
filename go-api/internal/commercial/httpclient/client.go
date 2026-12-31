// Package httpclient implements Dify's existing billing and Enterprise APIs.
package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

type upstream struct {
	base, keyHeader, secret string
	client                  *http.Client
}

var errResponse = errors.New("invalid commercial service response")

type ServiceError struct {
	Status int
	Reason string
}

func (e *ServiceError) Error() string {
	return fmt.Sprintf("commercial service returned %d: %s", e.Status, e.Reason)
}

func New(cfg config.Config) (commercial.SaaSPort, commercial.EnterprisePort, error) {
	community := commercial.NewCommunityPorts()
	var saas commercial.SaaSPort = community
	var enterprise commercial.EnterprisePort = community
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	makeURL := func(raw, path, header, secret string) (upstream, error) {
		u, err := url.Parse(strings.TrimRight(raw, "/"))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || secret == "" {
			return upstream{}, fmt.Errorf("missing or invalid commercial endpoint or key for %s", path)
		}
		if !strings.HasSuffix(u.Path, path) {
			u.Path += path
		}
		return upstream{u.String(), header, secret, client}, nil
	}
	if cfg.Edition == "CLOUD" {
		billing, err := makeURL(cfg.BillingAPIURL, "/v1", "Billing-Api-Secret-Key", cfg.BillingAPISecretKey)
		if err != nil {
			return nil, nil, err
		}
		quota := billing
		if cfg.BillingQuotaAPIURL != "" {
			quota, err = makeURL(cfg.BillingQuotaAPIURL, "/v1", "Billing-Api-Secret-Key", cfg.BillingAPISecretKey)
			if err != nil {
				return nil, nil, err
			}
		}
		network := billing
		if cfg.NetworkAccessAPIURL != "" {
			network, err = makeURL(cfg.NetworkAccessAPIURL, "/v1", "Billing-Api-Secret-Key", cfg.BillingAPISecretKey)
			if err != nil {
				return nil, nil, err
			}
		}
		saas = &billingClient{main: billing, quota: quota, network: network}
	} else if cfg.Edition != "COMMUNITY" && cfg.Edition != "ENTERPRISE" {
		return nil, nil, errors.New("invalid DEPLOYMENT_EDITION")
	}
	if cfg.Edition == "ENTERPRISE" || cfg.RBACEnabled {
		e := &enterpriseClient{datasetOperators: cfg.DatasetOperators, rbacEnabled: cfg.RBACEnabled, enterprise: cfg.Edition == "ENTERPRISE"}
		var err error
		if e.enterprise {
			e.main, err = makeURL(cfg.EnterpriseAPIURL, "/inner/api", "Enterprise-Api-Secret-Key", cfg.EnterpriseAPISecret)
			if err != nil {
				return nil, nil, err
			}
		}
		if e.enterprise && (cfg.PluginManagerURL != "" || cfg.PluginManagerSecret != "") {
			// Existing deployments may supply an ingress prefix. Preserve it verbatim.
			suffix := ""
			if u, parseErr := url.Parse(cfg.PluginManagerURL); parseErr == nil && strings.Trim(u.Path, "/") == "" {
				suffix = "/v1/plugin-manager/inner"
			}
			e.manager, err = makeURL(cfg.PluginManagerURL, suffix, "Plugin-Manager-Inner-Api-Secret-Key", cfg.PluginManagerSecret)
			if err != nil {
				return nil, nil, err
			}
		}
		if cfg.RBACEnabled {
			raw := cfg.EnterpriseRBACAPIURL
			if raw == "" {
				raw = cfg.EnterpriseAPIURL
			}
			e.rbac, err = makeURL(raw, "/inner/api", "Enterprise-Api-Secret-Key", cfg.EnterpriseAPISecret)
			if err != nil {
				return nil, nil, err
			}
		}
		enterprise = e
	}
	return saas, enterprise, nil
}

func (u upstream) request(ctx context.Context, method, path string, query url.Values, headers http.Header, body, result any) error {
	var data io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.base+path, data)
	if err != nil {
		return err
	}
	req.URL.RawQuery = query.Encode()
	if headers != nil {
		req.Header = headers.Clone()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(u.keyHeader, u.secret)
	resp, err := u.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Query strings may contain login addresses.
		return fmt.Errorf("commercial service unavailable: %s %s", method, path)
	}
	defer func() { _ = resp.Body.Close() }()
	const maxBody = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(raw) > maxBody {
		return errResponse
	}
	raw = bytes.TrimSpace(raw)
	if resp.StatusCode != http.StatusOK {
		e := &ServiceError{Status: resp.StatusCode}
		var detail struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(raw, &detail) == nil {
			e.Reason = detail.Reason
		}
		return e
	}
	if len(raw) == 0 {
		return errResponse
	}
	valid := raw[0] == '{'
	switch result.(type) {
	case *json.RawMessage:
		valid = valid || raw[0] == '['
	case *time.Time:
		valid = raw[0] == '"'
	}
	if !valid || json.Unmarshal(raw, result) != nil {
		return errResponse
	}
	return nil
}
