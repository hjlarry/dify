package domain

import (
	"slices"
	"strconv"
	"strings"
)

// UpgradeSnapshot matches MarketplacePluginSnapshot, including the computed
// plugin_id in Redis. Package downloads always use the configured marketplace.
type UpgradeSnapshot struct {
	Org        string `json:"org"`
	Name       string `json:"name"`
	PluginID   string `json:"plugin_id"`
	Version    string `json:"latest_version"`
	Identifier string `json:"latest_package_identifier"`
	PackageURL string `json:"latest_package_url"`
}

func (v UpgradeSnapshot) Valid() bool {
	return v.PluginID == v.Org+"/"+v.Name && ValidIdentifier(v.Identifier) && strings.HasPrefix(v.Identifier, v.PluginID+":"+v.Version+"@")
}

func (u UpgradeSettings) Includes(p Installation, category, target string) bool {
	if !u.Valid() || u.Setting == "disabled" || p.Source != "marketplace" || category != target || !ValidCategory(target) || !ValidIdentifier(p.Identifier) || !strings.HasPrefix(p.Identifier, p.Plugin+":") {
		return false
	}
	switch u.Mode {
	case "partial":
		return slices.Contains(u.Include, p.Plugin)
	case "exclude":
		return !slices.Contains(u.Exclude, p.Plugin)
	}
	return true
}

// The 1.21.1 policy also follows marketplace rollbacks. For fix_only the
// fourth component must parse, but only the third component selects a change.
func (u UpgradeSettings) Changes(current, latest string) bool {
	if current == "" || latest == "" || current == latest {
		return false
	}
	switch u.Setting {
	case "latest":
		return true
	case "fix_only":
		a, ok := numericRelease(current)
		b, valid := numericRelease(latest)
		return ok && valid && a[0] == b[0] && a[1] == b[1] && a[2] != b[2]
	}
	return false
}

func numericRelease(v string) ([3]int, bool) {
	var core [3]int
	parts := strings.Split(v, ".")
	if len(parts) < 3 {
		return core, false
	}
	for i, s := range parts {
		n, err := strconv.Atoi(s)
		if err != nil {
			return core, false
		}
		if i < len(core) {
			core[i] = n
		}
	}
	return core, true
}

type PluginUpgrade struct {
	Tenant, Category, Lease string
	Settings                UpgradeSettings
}
