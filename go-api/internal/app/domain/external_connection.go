package domain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
)

const ExternalProfile = "a2a-1.0-http-json.v1"
const TraceabilityURI = "https://github.com/a2aproject/a2a-samples/extensions/traceability/v1"

type ExternalControl interface {
	ExternalIcon(context.Context, string, string) (bool, error)
	ExternalSecret(context.Context, Scope, string, string, bool) (ExternalCredential, error)
	SaveExternalVerification(context.Context, Scope, ExternalProof) error
	CommitExternal(context.Context, Scope, ExternalSave) (View, error)
	ChangeExternal(context.Context, Scope, ExternalChange) error
}

type ExternalGateway interface {
	FetchFile(context.Context, string, int) ([]byte, string, string, error)
	Exchange(context.Context, Connection, string, ExternalExchange) (ExternalReceipt, error)
	Verify(context.Context, ExternalVerify, string) (ExternalProof, error)
}

type ExternalVerify struct {
	Endpoint   string `json:"endpoint"`
	Auth       string `json:"auth_type"`
	Action     string `json:"credential_action"`
	Credential string `json:"credential"`
	Agent      string `json:"agent_id"`
	Expected   string `json:"expected_connection_revision_id"`
}

var externalBearer = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

func (v ExternalVerify) Validate() error {
	if len(v.Endpoint) == 0 || len(v.Endpoint) > 4096 || v.Agent != "" && uuid.Validate(v.Agent) != nil || v.Expected != "" && uuid.Validate(v.Expected) != nil || v.Agent == "" && v.Expected != "" {
		return ErrExternalInput
	}
	switch v.Action {
	case "keep", "replace", "remove", "":
	default:
		return ErrExternalInput
	}
	switch v.Auth {
	case "none":
		if v.Credential != "" {
			return ErrExternalInput
		}
	case "bearer":
		switch v.Action {
		case "keep":
			if v.Agent == "" || v.Credential != "" {
				return ErrExternalInput
			}
		case "replace":
			if len(v.Credential) > 8192 || !externalBearer.MatchString(v.Credential) {
				return ErrExternalInput
			}
		default:
			return ErrExternalInput
		}
	default:
		return ErrExternalInput
	}
	return nil
}

type ExternalCredential struct {
	Plain  string `json:"-"`
	Sealed string `json:"-"`
}

type ExternalProof struct {
	ID           string              `json:"verification_id"`
	Expires      time.Time           `json:"expires_at"`
	AuthCheck    string              `json:"auth_check"`
	Interface    string              `json:"interface_url"`
	Card         map[string]any      `json:"card"`
	Capabilities map[string]any      `json:"capabilities"`
	Warnings     map[string][]string `json:"warnings"`
	Created      time.Time           `json:"-"`
	Endpoint     string              `json:"-"`
	Expected     string              `json:"-"`
	Auth         string              `json:"-"`
	Sealed       string              `json:"-"`
	Fingerprint  string              `json:"-"`
}

type ExternalVerificationError struct {
	Reason     string              `json:"reason"`
	Subreason  string              `json:"subreason,omitempty"`
	CardErrors []map[string]string `json:"card_errors,omitempty"`
}

func (e *ExternalVerificationError) Error() string {
	switch e.Reason {
	case "authentication_failed":
		return "The external Agent rejected the authentication configuration."
	case "unsupported_protocol":
		return "The external Agent does not support the required A2A 1.0 HTTP+JSON profile."
	case "invalid_agent_card":
		return "The external Agent Card is invalid."
	default:
		return "Could not connect to the external Agent."
	}
}

// Python uses a sorted UTF-8 object for save receipts, and JSON with ASCII
// escapes for the Card digest. The same verification can span an engine switch.
func ExternalFingerprint(value map[string]any, ascii bool) (string, error) {
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	raw := strings.TrimSuffix(body.String(), "\n")
	if ascii {
		var b strings.Builder
		for _, r := range raw {
			if r < 127 {
				b.WriteRune(r)
				continue
			}
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, "\\u%04x", u)
			}
		}
		raw = b.String()
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

func HasTraceability(card map[string]any) bool {
	c, _ := card["capabilities"].(map[string]any)
	ext, _ := c["extensions"].([]any)
	for _, v := range ext {
		item, _ := v.(map[string]any)
		if item["uri"] == TraceabilityURI {
			return true
		}
	}
	return false
}

func ConnectionWarnings(old, card map[string]any) map[string][]string {
	tech, business := []string{}, []string{}
	if old != nil {
		for _, v := range [][2]string{{"defaultInputModes", "input_modes_narrowed"}, {"defaultOutputModes", "output_modes_narrowed"}} {
			previous, _ := old[v[0]].([]any)
			next, _ := card[v[0]].([]any)
			for _, x := range previous {
				if m, ok := x.(string); ok && !AcceptsMode(m, next) {
					tech = append(tech, v[1])
					break
				}
			}
		}
		before, _ := old["capabilities"].(map[string]any)
		next, _ := card["capabilities"].(map[string]any)
		if before["streaming"] == true && next["streaming"] != true {
			tech = append(tech, "streaming_removed")
		}
		auth := func(c map[string]any) []any {
			schemes, _ := c["securitySchemes"].(map[string]any)
			req, _ := c["securityRequirements"].([]any)
			if len(schemes) == 0 {
				schemes = nil
			}
			if len(req) == 0 {
				req = nil
			}
			return []any{schemes, req}
		}
		if !reflect.DeepEqual(auth(old), auth(card)) {
			tech = append(tech, "auth_requirements_changed")
		}
		if HasTraceability(old) && !HasTraceability(card) {
			tech = append(tech, "traceability_removed")
		}
		if old["name"] != card["name"] || old["description"] != card["description"] {
			business = append(business, "agent_info_changed")
		}
		if !reflect.DeepEqual(old["skills"], card["skills"]) {
			business = append(business, "skills_changed")
		}
	}
	return map[string][]string{"technical": tech, "business": business}
}

type ExternalSave struct {
	Verification string         `json:"verification_id"`
	Expected     string         `json:"expected_revision_id"`
	Key          string         `json:"idempotency_key"`
	Metadata     map[string]any `json:"metadata"`
}

func (v ExternalSave) Validate(agent string) error {
	if uuid.Validate(v.Verification) != nil || len(v.Key) == 0 || utf8.RuneCountInString(v.Key) > 255 {
		return ErrExternalInput
	}
	if agent != "" {
		if uuid.Validate(v.Expected) != nil || v.Metadata != nil {
			return ErrExternalInput
		}
	} else if v.Expected != "" {
		return ErrExternalInput
	}
	return ValidateExternalMetadata(v.Metadata)
}

func ValidateExternalMetadata(values map[string]any) error {
	for key, raw := range values {
		value, ok := raw.(string)
		if !ok && raw != nil {
			return ErrExternalInput
		}
		limit := 255
		switch key {
		case "name":
			if strings.TrimSpace(value) == "" {
				return ErrExternalInput
			}
		case "description":
			limit = 10000
		case "icon_type":
			if raw != nil && value != "emoji" && value != "link" && value != "image" {
				return ErrExternalInput
			}
		case "icon", "icon_background", "role":
		default:
			return ErrExternalInput
		}
		if utf8.RuneCountInString(value) > limit || strings.ContainsRune(value, 0) {
			return ErrExternalInput
		}
	}
	return nil
}

type ExternalChange struct {
	Kind     string
	Revision int
	Changes  map[string]any
	Enabled  bool
}
