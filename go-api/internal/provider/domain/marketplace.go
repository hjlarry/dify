package domain

import "strings"

// PluginVersion is the metadata shared by Studio and plugin discovery.
// The JSON names also match the five-minute cache used before the cutover.
type PluginVersion struct {
	PluginID         string `json:"plugin_id"`
	Version          string `json:"version"`
	Identifier       string `json:"unique_identifier"`
	Status           string `json:"status"`
	DeprecatedReason string `json:"deprecated_reason"`
	Alternative      string `json:"alternative_plugin_id"`
}

func (v PluginVersion) Valid() bool {
	return v.PluginID != "" && v.Version != "" && strings.HasPrefix(v.Identifier, v.PluginID+":"+v.Version+"@") && (v.Status == "active" || v.Status == "deleted")
}

type MarketplacePlugin struct {
	PluginID, Identifier, Version, Category string
	Label, Brief                            map[string]string
	AuthorizedCategory                      *string
	InstallCount                            int64
}

type MarketplacePage struct {
	Plugins []MarketplacePlugin
	Total   int
}

// ToolPackage exposes only the declaration needed to author a tool node.
// Output schemas stay local and are not dependency metadata.
type MarketplaceParameter struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Form    string `json:"form"`
	Default any    `json:"default"`
}
type MarketplaceAction struct {
	Name       string                 `json:"name"`
	Parameters []MarketplaceParameter `json:"parameters"`
	Output     Object                 `json:"-"`
}
type ToolPackage struct {
	Plugin     string              `json:"plugin_id"`
	Identifier string              `json:"identifier"`
	Provider   string              `json:"provider"`
	Tools      []MarketplaceAction `json:"tools"`
}
