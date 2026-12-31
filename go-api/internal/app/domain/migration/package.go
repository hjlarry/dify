package migration

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

type Version string

func (v *Version) UnmarshalJSON(raw []byte) error {
	if string(raw) != "1" && string(raw) != `"1"` {
		return errors.New("unsupported migration package version")
	}
	*v = "1"
	return nil
}

type Metadata struct {
	Version     Version           `json:"version"`
	SourceScope string            `json:"source_scope"`
	Sources     []Workspace       `json:"source_tenants"`
	Target      map[string]string `json:"target_tenant"`
	Created     string            `json:"created_at"`
	Secrets     bool              `json:"include_secrets"`
	Import      Options           `json:"import_options"`
}

// V1 keeps the original provider-specific fields in each section. Credentials
// can be present in tools and mcp_tools and must not be included in reports.
type Resource = map[string]any

type Package struct {
	Metadata      Metadata   `json:"metadata"`
	Workflows     []Resource `json:"workflows"`
	API           []Resource `json:"tools"`
	WorkflowTools []Resource `json:"workflow_tools"`
	MCP           []Resource `json:"mcp_tools"`
	Dependencies  []Resource `json:"dependencies"`
}

func NewPackage(selection Selection, source Workspace, at time.Time) Package {
	source.Mode = ""
	meta := Metadata{Version: "1", SourceScope: "single", Sources: []Workspace{source}, Created: at.UTC().Format(time.RFC3339), Secrets: selection.Secrets, Import: selection.Import}
	return Package{Metadata: meta, Workflows: []Resource{}, API: []Resource{}, WorkflowTools: []Resource{}, MCP: []Resource{}, Dependencies: []Resource{}}
}

func ReadPackage(input io.Reader) (Package, error) {
	var p Package
	p.Metadata.SourceScope = "single"
	dec := json.NewDecoder(input)
	dec.UseNumber()
	if err := dec.Decode(&p); err != nil {
		return Package{}, fmt.Errorf("invalid migration package: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return Package{}, errors.New("unexpected content after migration package")
	}
	if p.Metadata.Version != "1" || p.Metadata.SourceScope != "single" {
		return Package{}, errors.New("expected a single-workspace v1 migration package")
	}
	for key := range p.Metadata.Target {
		if key != "id" && key != "name" {
			return Package{}, errors.New("unsupported field in metadata.target_tenant")
		}
	}
	if err := p.Metadata.Import.Defaults(); err != nil {
		return Package{}, err
	}
	for _, section := range [][]Resource{p.Workflows, p.API, p.WorkflowTools, p.MCP, p.Dependencies} {
		for _, row := range section {
			if row == nil {
				return Package{}, errors.New("migration package sections must contain objects")
			}
		}
	}
	return p, nil
}
