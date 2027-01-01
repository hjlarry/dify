package domain

import (
	_ "embed"
	"sync"
)

// Generated alongside external_card.json from ResponseV1. The protocol's
// one-of validators are semantic rules and do not appear in Pydantic's schema.
//
//go:embed external_response.json
var externalResponseSchema []byte

var externalResponseValidator = sync.OnceValue(func() nodeValidator { return compileNodeValidator(externalResponseSchema) })

func ValidExternalResponse(doc map[string]any) bool {
	variants := 0
	for _, kind := range []string{"message", "task", "statusUpdate", "artifactUpdate"} {
		if doc[kind] != nil {
			variants++
		}
	}
	return variants == 1 && externalResponseValidator().schema.Validate(doc) == nil
}
