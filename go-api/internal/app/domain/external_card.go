package domain

import (
	_ "embed"
	"fmt"
	"strings"
	"sync"
)

// Generated from the pinned adapters/external_agents/types.py AgentCardV1
// with model_json_schema(by_alias=True), omitting annotation keywords.
//
//go:embed external_card.json
var externalCardSchema []byte

var externalCardValidator = sync.OnceValue(func() nodeValidator { return compileNodeValidator(externalCardSchema) })

func ValidateExternalCard(card map[string]any) error {
	validator := externalCardValidator()
	problems := settingErrors(validator.schema, card)
	if len(problems) == 0 {
		return nil
	}
	failure := &ExternalVerificationError{Reason: "invalid_agent_card"}
	for _, p := range problems {
		if len(failure.CardErrors) >= 10 {
			break
		}
		if p.Type == "extra_forbidden" || len(p.Location) == 0 {
			continue
		}
		// Only static, schema-owned field names can be reported. Maps like
		// securitySchemes contain provider-chosen keys and are never reflected.
		path := ""
		for i, part := range p.Location {
			switch v := part.(type) {
			case int:
				if v < 0 || v > 9999 {
					path = ""
				} else {
					path += fmt.Sprintf("[%d]", v)
				}
			case string:
				if i == 0 {
					if _, ok := validator.order[v]; ok {
						path = v
					}
				} else if strings.HasPrefix(path, "security") || strings.Contains(path, "params") || strings.Contains(path, "securityRequirements") {
					path = ""
				} else {
					path += "." + v
				}
			default:
				path = ""
			}
			if path == "" {
				break
			}
		}
		if path == "" || len(path) > 128 {
			continue
		}
		code := "invalid"
		if p.Type == "missing" {
			code = "missing"
		}
		failure.Subreason = "agent_card_field_invalid"
		failure.CardErrors = append(failure.CardErrors, map[string]string{"path": path, "code": code})
	}
	return failure
}
