package usecase

import (
	"context"
	"encoding/json"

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
