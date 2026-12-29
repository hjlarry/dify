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

type SitePatch struct {
	Title           *string `json:"title"`
	IconType        *string `json:"icon_type"`
	Icon            *string `json:"icon"`
	IconBackground  *string `json:"icon_background"`
	Description     *string `json:"description"`
	DefaultLanguage *string `json:"default_language"`
	Theme           *string `json:"chat_color_theme"`
	Inverted        *bool   `json:"chat_color_theme_inverted"`
	CustomDomain    *string `json:"customize_domain"`
	Copyright       *string `json:"copyright"`
	Privacy         *string `json:"privacy_policy"`
	Placeholder     *string `json:"input_placeholder"`
	Disclaimer      *string `json:"custom_disclaimer"`
	Strategy        *string `json:"customize_token_strategy"`
	PromptPublic    *bool   `json:"prompt_public"`
	ShowSteps       *bool   `json:"show_workflow_steps"`
	AnswerIcon      *bool   `json:"use_icon_as_answer_icon"`
}
