package domain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrSpaceDisabled = identity.Reject(503, "KNOWLEDGE_UNAVAILABLE", "KnowledgeFS capability is unavailable.")
	ErrSpaceDenied   = identity.Reject(403, "KNOWLEDGE_ACCESS_DENIED", "Knowledge access is unavailable or revoked.")
	ErrSpaceRequest  = identity.Reject(400, "KNOWLEDGE_INVALID_REQUEST", "Invalid knowledge command or execution context.")
	ErrSpaceConfig   = identity.Reject(409, "KNOWLEDGE_CONFIG_CHANGED", "Knowledge bindings changed. Start a new Agent turn.")
	ErrSpaceContext  = identity.Reject(403, "KNOWLEDGE_CONTEXT_INVALID", "A valid Agent execution context is required.")
)

type SpacePrincipal struct {
	Caller
	Channel string
}

func (p SpacePrincipal) Valid() bool {
	return p.Caller.Valid() && (p.Channel == "interactive" && p.Role == "account" || p.Channel == "agent" || p.Channel == "workflow")
}

type SpaceAccess struct {
	SpacePrincipal
	Control, Operation, Resource string
	// RenewTrace only comes from a grant issued earlier in the same request.
	RenewTrace string
	// Product is set by the Console and dataset API handlers. Permissions
	// come from the workspace's RBAC port, never from request data.
	Product     bool
	Permissions []commercial.SpacePermission
	// OpenFiles runs as a workspace member under both personal-agent switches.
	OpenFiles bool
	// Connection is the live OAuth grant for an account-only MCP tool.
	Connection string
	// Batch holds authorized control IDs. The Console pins each to its
	// expected remote ID in page order. MCP resolves its own sorted selection.
	Batch         []string
	SummarySpaces []string
}
type SpaceGrant struct {
	SpaceAccess
	Space, Trace, Fingerprint string
	ExpiresAt                 time.Time
	Revision                  int64
	Spaces                    []string
	Token                     string `json:"-"`
}

func (g SpaceGrant) ValidFor(a SpaceAccess) bool {
	if g.RenewTrace != a.RenewTrace || a.RenewTrace != "" && g.Trace != a.RenewTrace || g.SpacePrincipal != a.SpacePrincipal || g.Product != a.Product || !slices.Equal(g.Permissions, a.Permissions) || g.Control != a.Control || g.Operation != a.Operation || g.Resource != a.Resource || g.OpenFiles != a.OpenFiles || g.Connection != a.Connection || !slices.Equal(g.Batch, a.Batch) || !slices.Equal(g.SummarySpaces, a.SummarySpaces) || len(a.SummarySpaces) > 0 && !slices.Equal(g.Spaces, a.SummarySpaces) {
		return false
	}
	return len(g.Spaces) == len(a.Batch) && validResource(g.Space) && g.Trace != "" && g.Token != "" && !strings.ContainsAny(g.Trace+g.Token, "\r\n")
}

type IssueSpace func(context.Context, SpaceAccess) (SpaceGrant, error)
type SpaceImage func(context.Context, SpacePrincipal, string) (QueryImage, error)

const ImageGrantHeader = "X-Knowledge-FS-Query-Image-Grants"

// Query image grants belong exclusively to the internal transport header.
// A workspace preview uses authenticated uploads without app image grants.
func SpaceImages(list []QueryImage, preview bool) ([]Object, string, error) {
	images := make([]Object, len(list))
	grants := make([]string, len(list))
	seen := map[string]bool{}
	var total int64
	for i, img := range list {
		if img.Upload == "" || seen[img.Upload] || len(img.Grant) > 2048 || preview != (img.Grant == "") || img.Size < 0 || img.Size > 10<<20 {
			return nil, "", ErrRetrieval
		}
		total += img.Size
		if total > 32<<20 {
			return nil, "", identity.Reject(400, "QUERY_IMAGE_TOTAL_TOO_LARGE", "Query images exceed the aggregate byte budget.")
		}
		seen[img.Upload] = true
		images[i] = Object{"uploadFileId": img.Upload}
		grants[i] = img.Grant
	}
	if len(list) > 4 {
		return nil, "", ErrRetrieval
	}
	if preview || len(list) == 0 {
		return images, "", nil
	}
	raw, err := json.Marshal(Object{"g": grants, "v": 1})
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	if err != nil || len(encoded) > 6<<10 {
		return nil, "", ErrRetrieval
	}
	return images, encoded, nil
}
