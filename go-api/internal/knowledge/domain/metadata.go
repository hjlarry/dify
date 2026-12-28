package domain

import (
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrMetadata = identity.Reject(404, "not_found", "Metadata not found.")
	ErrDocument = identity.Reject(404, "not_found", "Document not found.")
)

type Field struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func (f Field) Validate() error {
	if strings.TrimSpace(f.Name) == "" || strings.ContainsRune(f.Name, 0) {
		return Invalid("Metadata name is required.")
	}
	if utf8.RuneCountInString(f.Name) > 255 {
		return Invalid("Metadata name cannot exceed 255 characters.")
	}
	for _, b := range BuiltinMetadata() {
		if b["name"] == f.Name {
			return Invalid("Metadata name already exists in Built-in fields.")
		}
	}
	if f.ID == "" && f.Type != "string" && f.Type != "time" && f.Type != "number" {
		return Invalid("Invalid metadata field type.")
	}
	return nil
}
func (f Field) Accept(value any) error {
	if value == nil {
		return nil
	}
	if f.Type == "string" {
		if _, ok := value.(string); ok {
			return nil
		}
	}
	if f.Type == "number" || f.Type == "time" {
		switch n := value.(type) {
		case int, int64:
			return nil
		case float64:
			if !math.IsNaN(n) && !math.IsInf(n, 0) {
				return nil
			}
		case json.Number:
			if _, err := n.Float64(); err == nil {
				return nil
			}
		}
	}
	return Invalid("Metadata field '" + f.Name + "' requires a " + f.Type + " value or null.")
}

type MetadataValue struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value any    `json:"value"`
}
type MetadataOperation struct {
	Document string          `json:"document_id"`
	Values   []MetadataValue `json:"metadata_list"`
	Partial  bool            `json:"partial_update"`
}
