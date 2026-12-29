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
