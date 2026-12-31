package usecase

import (
	"context"
	"encoding/json"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type LicenseLimit struct {
	Enabled bool  `json:"enabled"`
	Size    int32 `json:"size"`
	Limit   int32 `json:"limit"`
}
type LicenseDetail struct {
	Status       string       `json:"status"`
	ExpiredAt    string       `json:"expired_at"`
	Workspaces   LicenseLimit `json:"workspaces"`
	Seats        LicenseLimit `json:"seats"`
	ExpiryNotice bool         `json:"license_expiry_notice_enabled"`
}

// Keep seat counts and expiry dates out of the public system feature snapshot.
func (c *Console) LicenseDetail(ctx context.Context) (LicenseDetail, error) {
	result := LicenseDetail{Status: "none"}
	if !c.Config.EnterpriseEnabled {
		return result, nil
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return result, err
	}
	result.ExpiryNotice = c.Config.LicenseExpiryNotice
	if info["License"] == nil {
		return result, nil
	}
	data, ok := info["License"].(fields)
	if !ok {
		return result, domain.ErrUnavailable
	}
	if len(data) == 0 {
		return result, nil
	}
	result.Status = license(info)
	result.ExpiredAt, _ = data["expiredAt"].(string)
	for name, target := range map[string]*LicenseLimit{"workspaces": &result.Workspaces, "licensedSeats": &result.Seats} {
		if data[name] == nil {
			continue
		}
		var q struct {
			Enabled     bool
			Used, Limit int32
		}
		raw, err := json.Marshal(data[name])
		if err != nil || json.Unmarshal(raw, &q) != nil {
			return result, domain.ErrUnavailable
		}
		*target = LicenseLimit{Enabled: q.Enabled, Size: q.Used, Limit: q.Limit}
	}
	return result, nil
}

func licenseTTL(status string) time.Duration {
	switch status {
	case "active", "expiring":
		return 10 * time.Minute
	case "inactive", "expired", "lost", "none":
		return 30 * time.Second
	}
	return 0
}

// AdmissionLicense distinguishes an explicit "none" from an unverifiable
// license. Public feature defaults must never authorize a request here.
func (c *Console) AdmissionLicense(ctx context.Context) string {
	if status := c.Sessions.CachedLicense(ctx); licenseTTL(status) > 0 {
		return status
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return ""
	}
	data, _ := info["License"].(fields)
	if len(data) == 0 {
		return ""
	}
	status := "inactive"
	if value, present := data["status"]; present {
		status, _ = value.(string)
	}
	ttl := licenseTTL(status)
	if ttl == 0 {
		return ""
	}
	c.Sessions.CacheLicense(ctx, status, ttl)
	return status
}
