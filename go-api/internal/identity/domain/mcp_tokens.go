package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

func OAuthDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

type MCPSecrets struct {
	AccessDigest, RefreshDigest string
	AccessExpiry, RefreshExpiry time.Time
}

type MCPConnect struct {
	GrantID  string
	Resource MCPResource
	Code     MCPAuthorizationCode
	Secrets  MCPSecrets
}

type MCPRotation struct {
	GrantID, RefreshDigest, ClientID string
	Resource                         MCPResource
	CorrectResource                  bool
	Secrets                          MCPSecrets
}

type MCPRevocation struct {
	GrantID, Resource string
	Invalidated       []string
}

type MCPTokenUpdate struct {
	Replaced    []string
	Scope       string
	Invalidated []string
}

var (
	ErrMCPRefresh         = Reject(400, "invalid_grant", "The refresh token is invalid")
	ErrMCPRefreshReused   = Reject(400, "invalid_grant", "The refresh token was already used")
	ErrMCPRefreshInactive = Reject(400, "invalid_grant", "The refresh token is no longer valid")
	ErrMCPRefreshOwner    = Reject(400, "invalid_grant", "The refresh token belongs to another client")
	ErrMCPTarget          = Reject(400, "invalid_target", "resource does not match the authorization")
	ErrMCPSignInCap       = Reject(400, "invalid_grant", "The account has the most sign-ins this MCP server allows; disconnect one and sign in again")
	ErrMCPInvalidCode     = Reject(400, "invalid_grant", "The authorization code is invalid")
)

func (r MCPResource) TokenClient() string {
	if r.Path == KnowledgeResource {
		return "knowledge-agent"
	}
	return "dify-mcp"
}

func MCPDeviceLabel(name, workspace, grantID string) string {
	suffix := " · " + grantID
	label := []rune(name + " · " + workspace)
	return string(label[:min(len(label), 191-len([]rune(suffix)))]) + suffix
}
