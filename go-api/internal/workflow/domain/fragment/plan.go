package fragment

type Parameter struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Form    string `json:"form"`
	Default any    `json:"default"`
}
type PackageTool struct {
	Name       string      `json:"name"`
	Parameters []Parameter `json:"parameters"`
	Output     Object      `json:"-"`
}
type Dependency struct {
	Plugin     string        `json:"plugin_id"`
	Identifier string        `json:"identifier"`
	Provider   string        `json:"provider"`
	Tools      []PackageTool `json:"tools"`
}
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

type Model struct{ Provider, Name string }

func emptyPlan() Plan { return Plan{Operations: []Operation{}, Dependencies: []Dependency{}} }
