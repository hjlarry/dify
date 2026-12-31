package domain

import "time"

type OpenWorkspace struct {
	Tenant  string   `json:"tenant"`
	All     bool     `json:"unrestricted"`
	Allowed []string `json:"allowed"`
}

type OpenAppsFilter struct {
	Account               string
	Workspaces            []OpenWorkspace
	AllApps               bool
	Bound                 []string
	ExactID, Mode, Search string
	Page, Limit           int
}

type OpenApp struct {
	ID, Name, Description, Mode, Tenant, WorkspaceName string
	UpdatedAt                                          time.Time
}

// OpenSettings keeps the two access switches separate from publication.
// Only agent apps require a publish-visible snapshot to advertise access.
type OpenSettings struct {
	Info, Site, SiteResult         View
	APIEnabled, SiteEnabled, Ready bool
	RPM, RPH                       int32
	KeyCount                       int64
}

type SettingsChange struct {
	Mode, AgentID      string
	APIEnabled         *bool
	Info               *Patch
	Role               *string
	Site               *SitePatch
	SiteEnabled        *bool
	RotateSite         bool
	InitializingAccess bool // Restoring defaults after the Enterprise policy write is part of creation.
}
