package connection

import (
	"maps"
	"slices"
)

// Choices are keyed only by independent authorization nodes. The empty
// string denotes an explicit null in a submitted request.
type Choices map[string]string

func (c Choices) IDs() []string {
	ids := map[string]bool{}
	for _, id := range c {
		if id != "" {
			ids[id] = true
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

type SelectionInput struct {
	Revision, Conversation string
	Choices                Choices
}

type Choice struct {
	Node, Provider string
	Guard          Guard
}

type Selection struct {
	Workflow, Conversation string
	Chosen                 []Choice
	Approval               Acceptance
}

type Configuration struct {
	Connections map[string]*Summary `json:"connections"`
	Reauthorize bool                `json:"reauthorization_required"`
}

func Approval(submitted, current string) Acceptance {
	a := Acceptance{Revision: current}
	if submitted != current {
		a.Source = submitted
	}
	return a
}
