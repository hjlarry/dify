package transport_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type enterpriseLicense struct {
	commercial.CommunityPorts
	info  map[string]any
	calls int
}

func (e *enterpriseLicense) SystemInfo(context.Context) (map[string]any, error) {
	e.calls++
	return e.info, nil
}

func TestLicenseDetail(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	const path = "/console/api/system-features/license"
	quota := func(on bool, n, m float64) map[string]any {
		return map[string]any{"enabled": on, "size": n, "limit": m}
	}
	e := &enterpriseLicense{}
	f.auth.Enterprise = e
	zero := quota(false, 0, 0)
	got := payload(f.expect("GET", path, "", jar, 200))
	if got["status"] != "none" || got["expired_at"] != "" || got["license_expiry_notice_enabled"] != false || !reflect.DeepEqual(got["workspaces"], zero) || !reflect.DeepEqual(got["seats"], zero) || e.calls != 0 {
		t.Fatal(got, e.calls)
	}
	cfg := &f.auth.Config
	cfg.Edition, cfg.EnterpriseEnabled, cfg.LicenseExpiryNotice = "ENTERPRISE", true, true
	jar = collect(f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200))
	info := map[string]any{
		"status": "expiring", "expiredAt": "2027-02-28T18:00:00Z",
		"workspaces":    map[string]any{"enabled": false, "used": 5.0, "limit": 0.0},
		"licensedSeats": map[string]any{"enabled": true, "used": 2.0, "limit": 10.0}, "ignored": "private",
	}
	e.info = map[string]any{"License": info}
	f.expect("GET", path, "", nil, 401)
	public := payload(f.expect("GET", "/console/api/system-features", "", nil, 200))
	if !reflect.DeepEqual(public["license"], map[string]any{"status": "expiring"}) {
		t.Fatal(public["license"])
	}
	want := map[string]any{"status": "expiring", "expired_at": info["expiredAt"], "workspaces": quota(false, 5, 0), "seats": quota(true, 2, 10), "license_expiry_notice_enabled": true}
	if v := payload(f.expect("GET", path, "", jar, 200)); !reflect.DeepEqual(v, want) {
		t.Fatal(v)
	}
	cfg.LicenseExpiryNotice = false
	info["status"] = "active"
	want["status"] = "active"
	want["license_expiry_notice_enabled"] = false
	if v := payload(f.expect("GET", path, "", jar, 200)); !reflect.DeepEqual(v, want) {
		t.Fatal(v)
	}
	info["licensedSeats"] = map[string]any{"used": 1.5}
	f.expect("GET", path, "", jar, 503)
}
