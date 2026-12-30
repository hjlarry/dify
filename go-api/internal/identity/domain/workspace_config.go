package domain

import "encoding/json"

type WorkspaceBrand struct {
	Remove bool    `json:"remove_webapp_brand"`
	Logo   *string `json:"replace_webapp_logo"`
}

type WorkspaceChanges struct {
	Name   *string
	Remove *bool
	Logo   *string
}

func (w Workspace) Brand() (WorkspaceBrand, error) {
	var b WorkspaceBrand
	if w.CustomConfig == nil || *w.CustomConfig == "" {
		return b, nil
	}
	err := json.Unmarshal([]byte(*w.CustomConfig), &b)
	return b, err
}
