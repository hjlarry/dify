package fragment

import (
	"encoding/json"
	"strconv"
	"strings"
)

type Coordinate float64

func (v Coordinate) MarshalJSON() ([]byte, error) {
	s := strconv.FormatFloat(float64(v), 'g', -1, 64)
	if !strings.ContainsAny(s, ".Ee") {
		s += ".0"
	}
	return []byte(s), nil
}

type Point struct {
	X Coordinate `json:"x"`
	Y Coordinate `json:"y"`
}

type Link struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Handle string `json:"handle"`
}

type Summary struct {
	References [][]string  `json:"references"`
	Distance   *Coordinate `json:"distance"`
	Parent     string      `json:"parent"`
	Handles    []string    `json:"handles"`
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Kind       string      `json:"type"`
	Position   Point       `json:"position"`
	Outputs    []string    `json:"outputs"`
}

type VariableSummary struct {
	Name string `json:"name"`
	Type string `json:"value_type"`
}

// Canvas is the only snapshot visible in /canvas.json. In particular
// there is no route from this type to raw node data or variable values.
type Canvas struct {
	FocusedID    string            `json:"focused_id"`
	Settings     Object            `json:"focused_settings"`
	Types        []string          `json:"available_types"`
	Nodes        []Summary         `json:"nodes"`
	Origin       Point             `json:"origin"`
	Links        []Link            `json:"links"`
	Environment  []VariableSummary `json:"environment_variables"`
	Conversation []VariableSummary `json:"conversation_variables"`
}

type Node struct {
	order     fieldOrder
	ID        string   `json:"id"`
	Parent    string   `json:"parent"`
	Data      Object   `json:"data"`
	Outputs   []string `json:"outputs"`
	Handles   []string `json:"handles"`
	Protected bool     `json:"protected"`
}

func (n Node) Kind() string { return text(n.Data["type"]) }

type Variable struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"value_type"`
	Value       any    `json:"value"`
	Description string `json:"description"`
}

type Draft struct {
	Nodes        []Node     `json:"nodes"`
	Links        []Link     `json:"links"`
	Environment  []Variable `json:"environment_variables"`
	Conversation []Variable `json:"conversation_variables"`
}

type Turn struct {
	Instruction   string `json:"instruction"`
	Clarification string `json:"clarification"`
}

type Request struct {
	Canvas
	Draft       *Draft `json:"draft"`
	Effort      string `json:"reasoning_effort"`
	ApplyError  string `json:"apply_error"`
	Previous    []Turn `json:"previous_turns"`
	Instruction string `json:"instruction"`
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func ParseRequest(body Object) (Request, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return Request{}, err
	}
	return parseRequest(body, data)
}

// DecodeRequest retains the wire order of nested node settings.
func DecodeRequest(data []byte) (Request, error) {
	var body Object
	if err := json.Unmarshal(data, &body); err != nil {
		return Request{}, err
	}
	return parseRequest(body, data)
}

func parseRequest(body Object, data []byte) (Request, error) {
	if err := contracts().validators["request"].Validate(body); err != nil {
		return Request{}, err
	}
	r := Request{Effort: "low", Canvas: Canvas{Settings: Object{}, Types: []string{}, Environment: []VariableSummary{}, Conversation: []VariableSummary{}}}
	if err := decode(data, &r); err != nil {
		return Request{}, err
	}
	for i := range r.Nodes {
		n := &r.Nodes[i]
		n.Handles = nonNil(n.Handles)
		n.References = nonNil(n.References)
	}
	if d := r.Draft; d != nil {
		d.Environment = nonNil(d.Environment)
		d.Conversation = nonNil(d.Conversation)
		for i := range d.Nodes {
			n := &d.Nodes[i]
			n.Outputs = nonNil(n.Outputs)
			n.Handles = nonNil(n.Handles)
		}
		for i, raw := range list(obj(body["draft"])["links"]) {
			if _, ok := obj(raw)["handle"]; !ok {
				d.Links[i].Handle = "source"
			}
		}
	}
	return r, nil
}
