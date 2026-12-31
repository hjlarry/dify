package domain

import (
	"context"
	"strings"
	"time"
)

const OpenAPIResource = "/openapi/v1/mcp"

var ErrOpenSession = Reject(404, "not_found", "session not found")

type OAuthSession struct {
	ID, Prefix, Client, Device string
	CreatedAt, ExpiresAt       time.Time
	LastUsedAt                 *time.Time
}

type OAuthStore interface {
	ActiveDeviceEmail(ctx context.Context, email string) (bool, error)
	RotateDeviceToken(ctx context.Context, in DeviceToken) (DeviceRotation, error)
	UndoDeviceToken(ctx context.Context, rotation DeviceRotation) (bool, error)
	DeviceTokenLive(ctx context.Context, id, digest string) (bool, error)
	ConnectMCP(ctx context.Context, in MCPConnect) (MCPTokenUpdate, error)
	MCPRefreshGrant(ctx context.Context, digest string) (grantID, path string, err error)
	RotateMCP(ctx context.Context, in MCPRotation) (MCPTokenUpdate, error)
	RevokeMCP(ctx context.Context, grant, digest string) (MCPRevocation, error)
	KnowledgeGrants(ctx context.Context, tenant, account string) ([]KnowledgeGrant, error)
	KnowledgeOwner(ctx context.Context, tenant, id string) (KnowledgeOwner, error)
	CreateKnowledgeToken(ctx context.Context, grant KnowledgeGrant, digest string) error
	SetKnowledgeSelection(ctx context.Context, tenant, account, id string, controls []string) error
	SetKnowledgeAgentAccess(ctx context.Context, tenant, account string, enabled bool) error
	KnowledgeConnection(ctx context.Context, token, digest string) (KnowledgeConnection, error)
	MCPKnowledgeSwitch(ctx context.Context, tenant string) (bool, error)
	MCPKnowledgeChoices(ctx context.Context, tenant, account string, ids []string) ([]MCPKnowledgeChoice, error)
	CountOtherMCPConnections(ctx context.Context, account, tenant, clientRef string, resources []string) (int, error)
	FindMCPClient(ctx context.Context, clientID string) (MCPClient, error)
	SaveMCPMetadata(ctx context.Context, client MCPClient) (MCPClient, error)
	RegisterMCPClient(ctx context.Context, client MCPClient) error
	PruneOAuthSessions(context.Context, time.Time) error
	OAuthSessions(ctx context.Context, account string, page, limit int) ([]OAuthSession, int, error)
	RevokeOAuthSession(ctx context.Context, account, token string) ([]string, error)
	MCPConnections(ctx context.Context, account string, resources []string) ([]MCPConnection, error)
	RevokeMCPConnection(ctx context.Context, account, grant string, resources []string) ([]string, error)
	OAuthBearer(context.Context, OAuthCredential) (OAuthBearer, error)
}

// Only the digest enters persistent storage. A device token has no grant
// and works solely for OpenAPI. Other tokens require a live grant from the
// addressed resource, even if they have the same prefix as a device token.
type OAuthCredential struct {
	Digest      string
	External    bool
	Resource    string
	AllowGrants bool
}

type OAuthBearer struct {
	Token, Account, Status, Client, Email, Issuer string
	CreatedAt, ExpiresAt                          time.Time
	Grant, Tenant, Scope                          string
}

func (k OAuthCredential) Accepts(b OAuthBearer, prefix, resource string) bool {
	if k.External {
		if b.Account != "" || prefix != "dfoe_" {
			return false
		}
	} else if b.Account == "" || (prefix != "dfoa_" && prefix != "dfok_") {
		return false
	}
	if b.Grant == "" {
		return k.Resource == OpenAPIResource
	}
	return !k.External && k.AllowGrants && resource != "" && resource == k.Resource
}

func (b OAuthBearer) Allows(write bool) bool {
	if b.Grant == "" {
		return true
	}
	for _, s := range strings.Fields(b.Scope) {
		if s == "openapi:write" || !write && s == "openapi:read" {
			return true
		}
	}
	return false
}
