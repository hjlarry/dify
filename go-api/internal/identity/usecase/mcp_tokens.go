package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const mcpAccessTTL = time.Hour

type MCPTokens struct {
	Access    string `json:"access_token"`
	Type      string `json:"token_type"`
	ExpiresIn int    `json:"expires_in"`
	Refresh   string `json:"refresh_token"`
	Scope     string `json:"scope"`
}

func (c *Console) mintMCP() (MCPTokens, domain.MCPSecrets, error) {
	var random [64]byte
	if _, err := rand.Read(random[:]); err != nil {
		return MCPTokens{}, domain.MCPSecrets{}, err
	}
	encode := base64.RawURLEncoding.EncodeToString
	tokens := MCPTokens{Access: "dfoa_" + encode(random[:32]), Refresh: "dfor_" + encode(random[32:]), Type: "Bearer", ExpiresIn: int(mcpAccessTTL.Seconds())}
	ttl := c.Config.OAuthRefreshTTL
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	now := time.Now().UTC()
	return tokens, domain.MCPSecrets{AccessDigest: domain.OAuthDigest(tokens.Access), RefreshDigest: domain.OAuthDigest(tokens.Refresh), AccessExpiry: now.Add(mcpAccessTTL), RefreshExpiry: now.Add(ttl)}, nil
}

var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
var errMCPDisabled = domain.Reject(400, "invalid_request", "MCP connections are not enabled")
var errReplayedCode = domain.Reject(400, "invalid_grant", "The authorization code was already used")

func (c *Console) mcpResource(path string) (domain.MCPResource, bool) {
	for _, r := range c.MCPResources() {
		if r.Matches(path) {
			return r, true
		}
	}
	return domain.MCPResource{}, false
}

func checkMCPRedemption(form map[string]any, payload *domain.MCPAuthorizationCode, resource domain.MCPResource, issuer string) error {
	if form["client_id"] != payload.ClientID {
		return domain.ErrMCPInvalidCode
	}
	if uri := form["redirect_uri"]; uri != nil && uri != payload.RedirectURI {
		return domain.Reject(400, "invalid_grant", "redirect_uri does not match the authorization")
	}
	if target, _ := form["resource"].(string); target != "" && !resource.NamesURL(issuer, target) {
		return domain.ErrMCPTarget
	}
	verifier, _ := form["code_verifier"].(string)
	sum := sha256.Sum256([]byte(verifier))
	proof := base64.RawURLEncoding.EncodeToString(sum[:])
	if !verifierPattern.MatchString(verifier) || !hmac.Equal([]byte(proof), []byte(payload.Challenge)) {
		return domain.Reject(400, "invalid_grant", "PKCE verification failed")
	}
	return nil
}

func (c *Console) ExchangeMCP(ctx context.Context, form map[string]any, issuer string) (MCPTokens, error) {
	if c.RequireMCP() != nil {
		return MCPTokens{}, errMCPDisabled
	}
	switch form["grant_type"] {
	case "authorization_code":
		return c.exchangeMCPCode(ctx, form, issuer)
	case "refresh_token":
		return c.rotateMCP(ctx, form, issuer)
	default:
		return MCPTokens{}, domain.Reject(400, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (c *Console) exchangeMCPCode(ctx context.Context, form map[string]any, issuer string) (MCPTokens, error) {
	var empty MCPTokens
	code, _ := form["code"].(string)
	if _, ok := form["client_id"].(string); !ok || code == "" {
		return empty, domain.Reject(400, "invalid_request", "code and client_id are required")
	}
	payload, err := c.Sessions.LoadMCPCode(ctx, code)
	if err != nil {
		return empty, err
	}
	if payload == nil {
		return empty, c.rejectSpentCode(ctx, code)
	}
	resource, ok := c.mcpResource(payload.ResourcePath)
	if !ok || !resource.Enabled {
		return empty, errMCPDisabled
	}
	id, err := uuid.NewV7()
	if err != nil {
		return empty, err
	}
	grant := id.String()
	reserved, err := c.Sessions.ReserveMCPCode(ctx, code, grant)
	if err != nil {
		return empty, err
	}
	if !reserved {
		return empty, c.rejectSpentCode(ctx, code)
	}
	if refusal := checkMCPRedemption(form, payload, resource, issuer); refusal != nil {
		if err = c.Sessions.ReleaseMCPCode(ctx, code, grant); err != nil {
			return empty, err
		}
		return empty, refusal
	}
	tokens, secrets, err := c.mintMCP()
	if err != nil {
		return empty, err
	}
	update, err := c.Accounts.ConnectMCP(ctx, domain.MCPConnect{GrantID: grant, Resource: resource, Code: *payload, Secrets: secrets})
	if err != nil {
		if errors.Is(err, domain.ErrMCPSignInCap) || errors.Is(err, domain.ErrMCPInvalidCode) {
			if release := c.Sessions.ReleaseMCPCode(ctx, code, grant); release != nil {
				return empty, release
			}
		}
		return empty, err
	}
	auditMCPCreated(ctx, resource.Path, grant, payload.AccountID, payload.TenantID, "oauth")
	for _, old := range update.Replaced {
		auditMCPRevoked(ctx, resource.Path, old, "replaced")
	}
	// A second redemption can arrive before the grant is visible. Finish
	// replay handling after commit even if the request has disconnected.
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	c.invalidateMCP(after, update.Invalidated)
	replayed, err := c.Sessions.MCPCodeReplayed(after, code)
	if err != nil || replayed {
		reason := "authorization_code_replayed"
		if err != nil {
			reason = "replay_check_failed"
		}
		if revoke := c.revokeMCP(after, grant, "", reason); revoke != nil {
			return empty, revoke
		}
		if err != nil {
			return empty, err
		}
		return empty, errReplayedCode
	}
	tokens.Scope = update.Scope
	return tokens, nil
}

func (c *Console) rejectSpentCode(ctx context.Context, code string) error {
	grant, err := c.Sessions.ReplayMCPCode(ctx, code)
	if err != nil {
		return err
	}
	if grant == "" {
		return domain.Reject(400, "invalid_grant", "The authorization code is invalid or expired")
	}
	if err = c.revokeMCP(ctx, grant, "", "authorization_code_replayed"); err != nil {
		return err
	}
	return errReplayedCode
}

func (c *Console) invalidateMCP(ctx context.Context, hashes []string) {
	if err := c.Sessions.InvalidateOAuth(ctx, hashes...); err != nil {
		slog.WarnContext(ctx, "OAuth bearer cache invalidation failed", "count", len(hashes))
	}
}

func (c *Console) revokeMCP(ctx context.Context, grant, digest, reason string) error {
	rev, err := c.Accounts.RevokeMCP(ctx, grant, digest)
	if err != nil {
		return err
	}
	if rev.GrantID != "" {
		auditMCPRevoked(ctx, rev.Resource, rev.GrantID, reason)
		c.invalidateMCP(ctx, rev.Invalidated)
	}
	return nil
}

func (c *Console) RevokeMCPToken(ctx context.Context, token string) error {
	if token == "" {
		return domain.Reject(400, "invalid_request", "token is required")
	}
	return c.revokeMCP(ctx, "", domain.OAuthDigest(token), "client_revocation")
}

func (c *Console) rotateMCP(ctx context.Context, form map[string]any, issuer string) (MCPTokens, error) {
	var empty MCPTokens
	client, _ := form["client_id"].(string)
	if client == "" {
		return empty, domain.Reject(400, "invalid_request", "refresh_token and client_id are required")
	}
	token, _ := form["refresh_token"].(string)
	digest := domain.OAuthDigest(token)
	grant, path, err := c.Accounts.MCPRefreshGrant(ctx, digest)
	if err != nil {
		return empty, err
	}
	resource, ok := c.mcpResource(path)
	if !ok {
		return empty, domain.ErrMCPRefresh
	}
	if !resource.Enabled {
		return empty, errMCPDisabled
	}
	target, _ := form["resource"].(string)
	tokens, secrets, err := c.mintMCP()
	if err != nil {
		return empty, err
	}
	update, err := c.Accounts.RotateMCP(ctx, domain.MCPRotation{GrantID: grant, RefreshDigest: digest, ClientID: client, CorrectResource: target == "" || resource.NamesURL(issuer, target), Resource: resource, Secrets: secrets})
	if errors.Is(err, domain.ErrMCPRefreshReused) {
		auditMCPRevoked(ctx, resource.Path, grant, "refresh_token_reused")
	}
	c.invalidateMCP(ctx, update.Invalidated)
	if err != nil {
		return empty, err
	}
	tokens.Scope = update.Scope
	return tokens, nil
}
