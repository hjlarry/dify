package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type MCPRequest struct {
	ResponseType string `json:"response_type"`
	ClientID     string `json:"client_id"`
	RedirectURI  string `json:"redirect_uri"`
	Challenge    string `json:"code_challenge"`
	Method       string `json:"code_challenge_method"`
	State        string `json:"state"`
	Scope        string `json:"scope"`
	Resource     string `json:"resource"`
}

type MCPAnswer struct {
	Approve   *bool    `json:"approve"`
	Workspace *string  `json:"workspace_id"`
	Reach     *string  `json:"reach"`
	Scopes    []string `json:"scopes"`
	Knowledge *struct {
		IDs []string `json:"knowledge_base_ids"`
	} `json:"knowledge_bases"`
}

type MCPConsent struct {
	Resource     domain.MCPResource
	Client       domain.MCPClient
	RedirectHost string
	Scopes       []string
	Knowledge    *MCPKnowledgeConsent
}

func (c *Console) requestedMCPResource(issuer, resource string, scopes []string) (domain.MCPResource, error) {
	var chosen, fallback domain.MCPResource
	for _, r := range c.MCPResources() {
		if resource != "" {
			if r.NamesURL(issuer, resource) {
				return r, nil
			}
			continue
		}
		if len(r.RequestedScopes(scopes)) != 0 {
			if chosen.Path != "" {
				return chosen, domain.Reject(422, "invalid_scope", "scope must belong to one MCP server; name it with resource")
			}
			chosen = r
		}
		if r.Path == domain.KnowledgeResource {
			fallback = r
		}
	}
	if resource != "" {
		return chosen, domain.Reject(422, "invalid_target", "resource must be the URL of an MCP server of this deployment")
	}
	if chosen.Path == "" {
		// Legacy knowledge clients did not send a resource parameter.
		return fallback, nil
	}
	return chosen, nil
}

func (c *Console) validateMCP(ctx context.Context, issuer string, in MCPRequest) (MCPConsent, error) {
	var page MCPConsent
	if err := c.RequireMCP(); err != nil {
		return page, err
	}
	if in.ResponseType != "code" {
		return page, domain.Reject(422, "unsupported_response_type", "response_type must be code")
	}
	client, err := c.ResolveMCPClient(ctx, in.ClientID)
	if err != nil {
		return page, err
	}
	if !client.AllowsRedirect(in.RedirectURI) {
		return page, domain.Reject(422, "invalid_redirect_uri", "redirect_uri is not registered for this client")
	}
	if in.Method != "S256" || !domain.MCPChallenge.MatchString(in.Challenge) {
		return page, domain.Reject(422, "invalid_request", "PKCE with code_challenge_method=S256 is required")
	}
	requested := strings.Fields(in.Scope)
	resource, err := c.requestedMCPResource(issuer, in.Resource, requested)
	if err != nil {
		return page, err
	}
	if !resource.Enabled {
		return page, domain.Reject(404, "agent_access_unavailable", "MCP connections are not enabled")
	}
	if utf8.RuneCountInString(in.State) > 1024 {
		return page, domain.Reject(422, "invalid_request", "state is too long")
	}
	scopes := resource.RequestedScopes(requested)
	if len(scopes) == 0 {
		scopes = resource.Scopes[:1]
	}
	redirect, _ := url.Parse(in.RedirectURI)
	return MCPConsent{Resource: resource, Client: client, RedirectHost: redirect.Host, Scopes: scopes}, nil
}

func (c *Console) DescribeMCP(ctx context.Context, sc domain.ConsoleSubject, issuer string, in MCPRequest) (MCPConsent, error) {
	page, err := c.validateMCP(ctx, issuer, in)
	if err != nil {
		return page, err
	}
	if page.Resource.Path == domain.KnowledgeResource {
		field, err := c.DescribeMCPKnowledge(ctx, sc.ID, sc.AccountID)
		if err != nil {
			return page, err
		}
		page.Knowledge = &field
	}
	return page, nil
}

func (c *Console) DecideMCP(ctx context.Context, sc domain.ConsoleSubject, issuer string, in MCPRequest, answer MCPAnswer) (string, error) {
	page, err := c.validateMCP(ctx, issuer, in)
	if err != nil {
		return "", err
	}
	if answer.Approve == nil || !*answer.Approve {
		return domain.MCPCallback(in.RedirectURI, issuer, in.State, "error", "access_denied"), nil
	}
	if answer.Workspace == nil || *answer.Workspace != sc.ID {
		return "", domain.Reject(409, "workspace_changed", "Your workspace changed. Reload the page and review the request again.")
	}
	tenant := sc.ID
	var grantTenant *string
	if answer.Reach != nil && !slices.Contains(page.Resource.Reaches(), *answer.Reach) {
		return "", domain.Reject(422, "invalid_request", "reach is not one this resource offers")
	}
	if answer.Reach != nil && *answer.Reach == "all" {
		tenant = ""
	} else {
		grantTenant = &tenant
	}
	count, err := c.Accounts.CountOtherMCPConnections(ctx, sc.AccountID, tenant, page.Client.ID, page.Resource.Paths())
	if err != nil {
		return "", err
	}
	if count >= domain.MCPSignInLimit {
		return "", mcpSignInLimit()
	}
	scopes, err := page.Resource.ChosenScopes(answer.Scopes)
	if err != nil {
		return "", err
	}
	var limits []string
	if page.Resource.Path == domain.KnowledgeResource {
		var ids []string
		if answer.Knowledge != nil {
			ids = answer.Knowledge.IDs
		}
		limits, err = c.CheckMCPKnowledge(ctx, sc.ID, sc.AccountID, ids)
		if err != nil {
			return "", err
		}
	} else if answer.Knowledge != nil {
		return "", domain.Reject(422, "invalid_request", "This server has no consent field")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	code := base64.RawURLEncoding.EncodeToString(raw[:])
	payload := domain.MCPAuthorizationCode{ClientRef: page.Client.ID, ClientID: page.Client.ClientID, ClientName: page.Client.Name, AccountID: sc.AccountID, TenantID: grantTenant, Scopes: scopes, Limits: limits, RedirectURI: in.RedirectURI, Challenge: in.Challenge, ResourcePath: page.Resource.Path}
	if err = c.Sessions.SaveMCPCode(ctx, code, payload); err != nil {
		return "", err
	}
	return domain.MCPCallback(in.RedirectURI, issuer, in.State, "code", code), nil
}

func mcpSignInLimit() error {
	return &domain.MCPConsentError{Rejection: domain.Reject(409, "sign_in_limit_reached", "You have 50 agents signed in to this MCP server. Disconnect one before connecting another."), Details: map[string]any{"limit": domain.MCPSignInLimit}}
}
