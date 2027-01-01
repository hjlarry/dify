package adapter

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

const externalCardPath = "/.well-known/agent-card.json"

var invalidToken = regexp.MustCompile(`(?i)^bearer[ \t]+(?:[a-z_]+=(?:"[^"]*"|[^, ]+),[ \t]*)*error=(?:"invalid_token"|invalid_token)(?:,[ \t]*[a-z_]+=(?:"[^"]*"|[^, ]+))*$`)

func (g *ExternalGateway) readCard(ctx context.Context, raw, token string, ext bool) (map[string]any, error) {
	res, err := g.request(ctx, "GET", raw, token, ext, false, nil)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, failure("connection_failed", "connection_timeout")
		}
		if errors.Is(err, outbound.ErrDestination) {
			return nil, failure("connection_failed", "invalid_a2a_endpoint")
		}
		return nil, failure("connection_failed", "")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401:
		reason := ""
		if token == "" {
			reason = "authentication_required"
		} else if challenges := res.Header.Values("WWW-Authenticate"); len(challenges) == 1 && invalidToken.MatchString(challenges[0]) {
			reason = "token_invalid_or_expired"
		}
		return nil, failure("authentication_failed", reason)
	case 403:
		return nil, failure("authentication_failed", "access_denied")
	case 404, 410:
		return nil, failure("connection_failed", "invalid_a2a_endpoint")
	case 429:
		return nil, failure("connection_failed", "rate_limited")
	}
	if res.StatusCode >= 500 {
		return nil, failure("connection_failed", "remote_service_error")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, failure("connection_failed", "invalid_a2a_endpoint")
	}
	rawCard, err := externalBody(res, 1<<20)
	if err != nil {
		return nil, failure("invalid_agent_card", "invalid_a2a_endpoint")
	}
	card, err := strictObject(rawCard)
	if err != nil {
		return nil, failure("invalid_agent_card", "invalid_a2a_endpoint")
	}
	if v, ok := card["protocolVersion"].(string); ok && v != "1.0" {
		return nil, failure("unsupported_protocol", "unsupported_protocol_version")
	}
	if err = domain.ValidateExternalCard(card); err != nil {
		return nil, err
	}
	return card, nil
}

func authAlternatives(card map[string]any, bearer bool) error {
	req, _ := card["securityRequirements"].([]any)
	if len(req) == 0 {
		return nil
	}
	schemes, _ := card["securitySchemes"].(map[string]any)
	needsBearer := false
	for _, raw := range req {
		names, _ := raw.(map[string]any)["schemes"].(map[string]any)
		if len(names) == 0 {
			return nil
		}
		supported := true
		for name := range names {
			item, _ := schemes[name].(map[string]any)
			auth, _ := item["httpAuthSecurityScheme"].(map[string]any)
			value, _ := auth["scheme"].(string)
			if !strings.EqualFold(value, "bearer") {
				supported = false
				break
			}
		}
		if supported && bearer {
			return nil
		}
		needsBearer = needsBearer || supported
	}
	if needsBearer {
		return failure("authentication_failed", "authentication_required")
	}
	return failure("authentication_failed", "unsupported_authentication")
}

func reflected(text, token string) bool {
	return token != "" && (strings.Contains(text, token) || strings.Contains(text, url.QueryEscape(token)))
}

// Do not propagate reflected credentials in keys, URLs, file bytes or logs.
func scrubExternal(value any, token string) (any, error) {
	if token == "" {
		return value, nil
	}
	switch v := value.(type) {
	case string:
		return strings.NewReplacer(token, "[REDACTED]", url.QueryEscape(token), "[REDACTED]").Replace(v), nil
	case map[string]any:
		for key, item := range v {
			if reflected(key, token) {
				return nil, failure("invalid_agent_card", "")
			}
			if str, ok := item.(string); ok {
				if key == "url" && reflected(str, token) {
					return nil, failure("invalid_agent_card", "")
				}
				if key == "raw" {
					b, _ := base64.StdEncoding.DecodeString(str)
					if reflected(str, token) || reflected(string(b), token) {
						return nil, failure("invalid_agent_card", "")
					}
				}
			}
			next, err := scrubExternal(item, token)
			if err != nil {
				return nil, err
			}
			v[key] = next
		}
	case []any:
		for i, item := range v {
			next, err := scrubExternal(item, token)
			if err != nil {
				return nil, err
			}
			v[i] = next
		}
	}
	return value, nil
}

func (g *ExternalGateway) Verify(ctx context.Context, in domain.ExternalVerify, token string) (domain.ExternalProof, error) {
	var proof domain.ExternalProof
	u, err := externalEndpoint(in.Endpoint)
	if err != nil {
		return proof, err
	}
	if reflected(in.Endpoint, token) {
		return proof, failure("invalid_agent_card", "")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), externalCardPath) {
		u.Path, u.RawPath = externalCardPath, ""
	}
	card, err := g.readCard(ctx, strings.TrimRight(u.String(), "/"), token, false)
	if err != nil {
		return proof, err
	}
	var remote map[string]any
	reason := "unsupported_transport"
	for _, raw := range card["supportedInterfaces"].([]any) {
		item := raw.(map[string]any)
		if item["protocolBinding"] != "HTTP+JSON" {
			continue
		}
		if item["protocolVersion"] == "1.0" {
			remote = item
			break
		}
		reason = "unsupported_protocol_version"
	}
	if remote == nil {
		return proof, failure("unsupported_protocol", reason)
	}
	target := remote["url"].(string)
	if err = checkedInterface(in.Endpoint, target); err != nil {
		return proof, err
	}
	tenant, _ := remote["tenant"].(string)
	if reflected(tenant, token) || reflected(target, token) {
		return proof, failure("invalid_agent_card", "")
	}
	if tenant == "." || tenant == ".." {
		return proof, failure("invalid_agent_card", "invalid_a2a_endpoint")
	}
	declaration := card["capabilities"].(map[string]any)
	extensions, _ := declaration["extensions"].([]any)
	required := []string{}
	for _, v := range extensions {
		ext := v.(map[string]any)
		if ext["required"] == true {
			if ext["uri"] != domain.TraceabilityURI {
				return proof, failure("unsupported_protocol", "unsupported_required_extension")
			}
			required = append(required, domain.TraceabilityURI)
		}
	}
	if err = authAlternatives(card, token != ""); err != nil {
		return proof, err
	}
	proof.AuthCheck = "not_exercised"
	if declaration["extendedAgentCard"] == true {
		if _, err = g.readCard(ctx, operationURL(target, tenant, "extendedAgentCard"), token, len(required) > 0); err != nil {
			return proof, err
		}
		if token != "" {
			proof.AuthCheck = "passed_for_read_endpoint"
		}
	}
	proof.Fingerprint, err = domain.ExternalFingerprint(card, true)
	if err != nil {
		return proof, err
	}
	delete(card, "signatures")
	for _, v := range extensions {
		delete(v.(map[string]any), "params")
	}
	if _, err = scrubExternal(card, token); err != nil {
		return proof, err
	}
	proof.Card = card
	proof.Interface = target
	proof.Capabilities = map[string]any{"required_extensions": required, "remote_tenant": remote["tenant"],
		"traceability_supported": domain.HasTraceability(card), "streaming": declaration["streaming"] == true}
	return proof, nil
}
