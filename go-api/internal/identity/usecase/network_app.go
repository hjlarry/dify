package usecase

import (
	"context"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type NetworkAppView struct {
	commercial.NetworkAppPolicy
	Available []string
}

type NetworkCoverage struct {
	Entitled   bool `json:"entitled"`
	Configured bool `json:"configured"`
	Enabled    bool `json:"enabled"`
	Covered    int  `json:"covered_count"`
	Available  int  `json:"available_count"`
}

func (c *Console) appPoints(ctx context.Context, t commercial.NetworkTarget) ([]string, error) {
	apps, err := c.Accounts.NetworkApps(ctx, t.Tenant, []string{t.App})
	if err != nil {
		return nil, err
	}
	a, ok := apps[t.App]
	if !ok {
		return nil, commercial.ErrNetworkAppMissing
	}
	return a.AvailablePoints()
}

func (c *Console) NetworkCoverage(ctx context.Context, t commercial.NetworkTarget) (NetworkCoverage, error) {
	var result NetworkCoverage
	available, err := c.appPoints(ctx, t)
	if err != nil {
		return result, err
	}
	status, err := c.SaaS.NetworkStatus(ctx, t)
	if err != nil {
		return result, err
	}
	result.Entitled, err = c.networkEntitlement(ctx, t.Tenant, status.Entitled)
	if err != nil {
		return result, err
	}
	result.Enabled, result.Configured = status.Enabled, status.Configured
	result.Available = len(available)
	for _, point := range available {
		if slices.Contains(status.Points, point) {
			result.Covered++
		}
	}
	return result, nil
}

func (c *Console) AppPolicy(ctx context.Context, t commercial.NetworkTarget, edit *commercial.NetworkBindingEdit) (NetworkAppView, error) {
	var result NetworkAppView
	available, err := c.appPoints(ctx, t)
	if err != nil {
		return result, err
	}
	result.Available = available
	if edit == nil {
		result.NetworkAppPolicy, err = c.SaaS.NetworkBinding(ctx, t)
		if err != nil {
			return result, err
		}
		result.Entitled, err = c.networkEntitlement(ctx, t.Tenant, result.Entitled)
		if err != nil {
			return result, err
		}
	} else {
		var unsupported []string
		for _, p := range edit.Points {
			if !slices.Contains(available, p) {
				unsupported = append(unsupported, p)
			}
		}
		if len(unsupported) > 0 {
			slices.Sort(unsupported)
			return result, domain.Reject(400, "network_access_unsupported_access_points", "Unsupported access points for this app: "+strings.Join(unsupported, ", ")+".")
		}
		result.NetworkAppPolicy, err = c.SaaS.UpdateNetworkBinding(ctx, t, *edit)
		if err != nil {
			return result, err
		}
		if result.Binding == nil {
			return result, commercial.ErrNetworkResponse
		}
	}
	// Preserve the saved switch and group even when the app changed modes.
	// A filtered read must never overwrite the control plane's binding.
	result.Effective = result.Effective && (edit != nil || result.Entitled)
	if result.Binding == nil {
		result.Effective = false
		return result, nil
	}
	b := *result.Binding
	b.Points = make([]string, 0, len(available))
	for _, p := range result.Binding.Points {
		if !slices.Contains(available, p) {
			continue
		}
		if slices.Contains(b.Points, p) {
			return result, commercial.ErrNetworkResponse
		}
		b.Points = append(b.Points, p)
	}
	result.Binding = &b
	result.Effective = result.Effective && b.Enabled && b.Group != nil && *b.Group != "" && len(b.Points) > 0
	return result, nil
}
