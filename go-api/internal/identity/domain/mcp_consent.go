package domain

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The Redis document is shared with the release authorization server.
// A nil tenant means all workspaces. Limits are knowledge space IDs only.
type MCPAuthorizationCode struct {
	ClientRef    string   `json:"client_ref"`
	ClientID     string   `json:"client_id"`
	ClientName   string   `json:"client_name"`
	AccountID    string   `json:"account_id"`
	TenantID     *string  `json:"tenant_id"`
	Scopes       []string `json:"scopes"`
	Limits       []string `json:"limits"`
	RedirectURI  string   `json:"redirect_uri"`
	Challenge    string   `json:"code_challenge"`
	ResourcePath string   `json:"resource_path"`
}

var MCPChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)

func (r MCPResource) Reaches() []string {
	if r.Path == OpenAPIResource {
		return []string{"workspace", "all"}
	}
	return []string{"workspace"}
}

func (r MCPResource) RequestedScopes(requested []string) []string {
	var scopes []string
	for _, scope := range r.Scopes {
		if slices.Contains(requested, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

func (r MCPResource) ChosenScopes(chosen []string) ([]string, error) {
	if chosen == nil {
		return r.Scopes[:1], nil
	}
	if len(chosen) == 0 {
		return nil, Reject(422, "invalid_scope", "Choose at least one scope")
	}
	for _, scope := range chosen {
		if !slices.Contains(r.Scopes, scope) {
			return nil, Reject(422, "invalid_scope", "scopes must be scopes of this resource")
		}
	}
	return r.RequestedScopes(chosen), nil
}

func (r MCPResource) NamesURL(issuer, resource string) bool {
	return r.Matches(strings.TrimPrefix(strings.TrimRight(resource, "/"), issuer)) && strings.HasPrefix(resource, issuer)
}

// Keep the client's query order and repeated keys. The OAuth response
// parameters always follow the original query.
func MCPCallback(address, issuer, state, key, value string) string {
	base, raw, _ := strings.Cut(address, "?")
	pairs := make([]string, 0, 4)
	add := func(k, v string) { pairs = append(pairs, url.QueryEscape(k)+"="+url.QueryEscape(v)) }
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		name, text, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(name)
		if err != nil {
			k = name
		}
		v, err := url.QueryUnescape(text)
		if err != nil {
			v = text
		}
		add(k, v)
	}
	add("iss", issuer)
	if state != "" {
		add("state", state)
	}
	add(key, value)
	return base + "?" + strings.Join(pairs, "&")
}
