package domain

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

//go:embed space_operations.json
var productRegistry []byte

type ProductOperation struct {
	Method, Path, Resource, Operation, Action, Transport string
	Permission                                           commercial.SpacePermission
	Callers                                              []string
	MaxRequest                                           int64 `json:"max_request"`
	MaxResponse                                          int64 `json:"max_response"`
}

var productOperations = func() map[string]ProductOperation {
	var m map[string]ProductOperation
	if err := json.Unmarshal(productRegistry, &m); err != nil {
		panic(err)
	}
	return m
}()

func ProductSpec(name string) (ProductOperation, bool) {
	op, ok := productOperations[name]
	op.Callers = slices.Clone(op.Callers)
	return op, ok
}

func ValidProductResource(id string) bool {
	return validResource(id) && utf8.RuneCountInString(id) <= 255 && strings.TrimSpace(id) == id
}

func (a SpaceAccess) productPolicy() (SpacePolicy, error) {
	var p SpacePolicy
	op, ok := productOperations[a.Operation]
	if !ok || a.Operation == "batchSpaceSummaries" || a.OpenFiles || a.Connection != "" || len(a.Batch)+len(a.SummarySpaces) != 0 || a.App != "" || a.SourceApp != "" || a.Run != "" || a.Workflow != "" ||
		uuid.Validate(a.Tenant) != nil || uuid.Validate(a.User) != nil || !slices.Contains(op.Callers, a.Channel) {
		return p, ErrSpaceDenied
	}
	if a.Channel == "interactive" && a.Role != "account" || a.Channel == "service" && a.Role != "dataset" {
		return p, ErrSpaceDenied
	}
	if a.Control == "namespace:"+a.Tenant {
		if a.Channel != "interactive" || op.Resource != "namespace" {
			return p, ErrSpaceDenied
		}
	} else if uuid.Validate(a.Control) != nil {
		return p, ErrSpaceDenied
	}
	switch op.Resource {
	case "namespace", "knowledge_space":
		if a.Resource != "" {
			return p, ErrSpaceDenied
		}
	case "document", "job", "query", "research_task", "source", "upload_session":
		if !ValidProductResource(a.Resource) {
			return p, ErrProductRequest
		}
	default:
		return p, ErrSpaceDenied
	}
	return SpacePolicy{Operation: op.Operation, Action: op.Action, ResourceType: op.Resource, Permission: op.Permission}, nil
}

type SpaceUpload struct {
	Filename, ContentType string
	Body                  []byte
}

// ProductCall carries only values prepared by Dify. The operation named by
// the grant determines the method, path, space and primary resource.
type ProductCall struct {
	Path, Query         map[string]string
	Payload             any
	Upload              *SpaceUpload
	Idempotency, Images string
}

type ProductFailure struct {
	Status     int
	Details    Object
	Violations []Object
}

func ProductViolation(status int, field, code string) error {
	return &ProductFailure{Status: status, Violations: []Object{{"field": []string{field}, "type": code}}}
}

func (e *ProductFailure) Error() string { return "KnowledgeFS rejected the operation" }
func (e *ProductFailure) Unwrap() error {
	if e.Status == 0 {
		return ErrRetrieval
	}
	return SpaceRejection(e.Status)
}

func ProductIdempotency(key string) error {
	code := ""
	switch {
	case key == "":
		code = "string_type"
	case utf8.RuneCountInString(key) < 8:
		code = "string_too_short"
	case utf8.RuneCountInString(key) > 255:
		code = "string_too_long"
	case strings.TrimSpace(key) != key || strings.IndexFunc(key, func(r rune) bool { return r < 32 || r > 126 }) >= 0:
		code = "value_error"
	default:
		return nil
	}
	return ProductViolation(400, "idempotency-key", code)
}
