package domain

// Source migrations keep OAuth access tokens and legacy encrypted settings
// out of operator reports. A snapshot covers one workspace and one plugin.
type SourceMigrationTarget struct{ Tenant, Provider string }

type LegacyBinding struct {
	ID          string
	AccessToken string `json:"-"`
	Settings    string `json:"-"`
}

type SourceSnapshot struct {
	Public   string
	Bindings []LegacyBinding
	Existing []SourceCredential
}
