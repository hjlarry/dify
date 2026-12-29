package domain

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
