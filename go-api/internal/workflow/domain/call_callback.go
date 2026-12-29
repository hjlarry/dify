package domain

import "github.com/langgenius/dify/go-api/internal/workflow/engine"

// ChildAccess contains server-resolved state only. It must not be
// serialized into callback responses or passed to model providers.
type ChildAccess struct {
	RootApp     string           `json:"-"`
	Work        CallWork         `json:"-"`
	Plan        *TemporaryConfig `json:"-"`
	Soul        AgentSoul        `json:"-"`
	Files       []engine.File    `json:"-"`
	Scope       AgentScope       `json:"-"`
	Participant string           `json:"-"`
}

func (a ChildAccess) AllowsDatasets(ids []string) bool {
	for _, set := range a.Soul.Knowledge.Sets {
		allowed := map[string]bool{}
		datasets, _ := set["datasets"].([]any)
		for _, v := range datasets {
			ds, _ := v.(map[string]any)
			id, _ := ds["id"].(string)
			if id != "" {
				allowed[id] = true
			}
		}
		matches := len(ids) > 0
		for _, id := range ids {
			if !allowed[id] {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}
