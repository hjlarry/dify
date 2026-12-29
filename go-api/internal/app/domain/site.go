package domain

type Site struct {
	Enabled    bool
	Settings   View
	Plan, Mode string
	Custom     struct {
		HideBrand bool   `json:"remove_webapp_brand"`
		Logo      string `json:"replace_webapp_logo"`
	}
}
