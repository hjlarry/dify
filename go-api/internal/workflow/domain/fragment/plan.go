package fragment

import provider "github.com/langgenius/dify/go-api/internal/provider/domain"

type Parameter = provider.MarketplaceParameter
type PackageTool = provider.MarketplaceAction
type Dependency = provider.ToolPackage

type Placement struct {
	ID     string     `json:"id"`
	Target string     `json:"target"`
	DX     Coordinate `json:"dx"`
	DY     Coordinate `json:"dy"`
}

type Changes struct {
	Nodes        []Node      `json:"nodes"`
	Removed      []string    `json:"removed"`
	Links        []Link      `json:"links"`
	Unlinked     []Link      `json:"unlinked"`
	Placements   []Placement `json:"placements"`
	Environment  []Variable  `json:"environment_variables"`
	Conversation []Variable  `json:"conversation_variables"`
}

type Plan struct {
	Operations    []Operation  `json:"operations"`
	Clarification string       `json:"clarification"`
	Dependencies  []Dependency `json:"dependencies"`
	Changes       *Changes     `json:"changes"`
}

type Model struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

func emptyPlan() Plan { return Plan{Operations: []Operation{}, Dependencies: []Dependency{}} }
