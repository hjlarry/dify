package domain

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

var (
	ErrPersonalMissing   = Reject(404, "not_found", "Personal access token not found.")
	ErrPersonalExpired   = Reject(403, "forbidden", "Personal access token has expired.")
	ErrPersonalReplay    = Reject(409, "conflict", "Idempotency key is already used by a different or revoked request.")
	ErrPersonalConflict  = Reject(409, "conflict", "Personal access token changed; reload before saving.")
	ErrPersonalResource  = Reject(403, "forbidden", "Selected resource is unavailable.")
	ErrPersonalWorkspace = Reject(403, "forbidden", "Selected workspace is unavailable.")
	ErrPersonalInvalid   = Reject(401, "unauthorized", "Invalid personal access token.")
)

type PersonalRef struct {
	Kind string `json:"resource_type"`
	ID   string `json:"resource_id"`
}
type PersonalScopes struct {
	ResourceMode  string
	Resources     []PersonalRef
	WorkspaceMode string
	Workspaces    []string
}

func validMode(mode string, n int) bool {
	return mode == "selected" && n > 0 || (mode == "none" || mode == "all") && n == 0
}

// Resource grants and workspace grants are independent. A token with both
// scopes set to none can still be used for identity discovery.
func (s *PersonalScopes) Normalize() error {
	if !validMode(s.ResourceMode, len(s.Resources)) || !validMode(s.WorkspaceMode, len(s.Workspaces)) {
		return Reject(400, "bad_request", "Invalid personal access token scope selection.")
	}
	for i, r := range s.Resources {
		id, err := uuid.Parse(r.ID)
		if err != nil || r.Kind != "app" && r.Kind != "dataset" && r.Kind != "app_deployment" {
			return ErrPersonalResource
		}
		s.Resources[i].ID = id.String()
	}
	for i, w := range s.Workspaces {
		id, err := uuid.Parse(w)
		if err != nil {
			return ErrPersonalWorkspace
		}
		s.Workspaces[i] = id.String()
	}
	slices.SortFunc(s.Resources, func(a, b PersonalRef) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) })
	s.Resources = slices.Compact(s.Resources)
	slices.Sort(s.Workspaces)
	s.Workspaces = slices.Compact(s.Workspaces)
	return nil
}

func (s PersonalScopes) AllowsWorkspace(tenant string) bool {
	return s.WorkspaceMode == "all" || s.WorkspaceMode == "selected" && slices.Contains(s.Workspaces, tenant)
}

func (s PersonalScopes) AllowsResource(kind, id string) bool {
	return s.ResourceMode == "all" || s.ResourceMode == "selected" && slices.Contains(s.Resources, PersonalRef{kind, id})
}

type PersonalGrant struct {
	Account, Token string
	PersonalScopes
	ResourceWorkspaces []string
}

// Discovery still requires a current membership. Being able to find an
// app's workspace grants no authority to administer the workspace.
func (g PersonalGrant) DiscoversWorkspace(id string) bool {
	return g.AllowsWorkspace(id) || g.ResourceMode == "all" || g.ResourceMode == "selected" && slices.Contains(g.ResourceWorkspaces, id)
}

type PersonalChange struct {
	Name    string
	Version int32
	Scopes  *PersonalScopes
}

func (c *PersonalChange) Normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 255 || strings.ContainsRune(c.Name, 0) {
		return Reject(400, "bad_request", "Name must contain between 1 and 255 characters.")
	}
	if c.Scopes != nil {
		return c.Scopes.Normalize()
	}
	return nil
}

type PersonalCreation struct {
	ID, Name, LastFour, Digest string
	Key                        *string
	Fingerprint                string
	Days                       int
	Scopes                     PersonalScopes
}

// Preserve Python's sorted grants, default JSON separators and ASCII
// escaping so an outstanding 1.21.1 creation retry is recognized.
func (s PersonalScopes) Fingerprint(name string, days int) (string, error) {
	var expiry any
	if days != 0 {
		expiry = json.Number(strconv.Itoa(days))
	}
	refs := make([]any, 0, len(s.Resources))
	for _, r := range s.Resources {
		refs = append(refs, []any{r.Kind, r.ID})
	}
	tenants := make([]any, 0, len(s.Workspaces))
	for _, id := range s.Workspaces {
		tenants = append(tenants, id)
	}
	var out strings.Builder
	if err := pyjson.SortedASCII(&out, []any{name, expiry, s.ResourceMode, refs, s.WorkspaceMode, tenants}); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(out.String()))
	return hex.EncodeToString(sum[:]), nil
}

type PersonalToken struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	LastFour       string     `json:"secret_last_four"`
	Created        time.Time  `json:"created_at"`
	Expires        *time.Time `json:"expires_at"`
	LastUsed       *time.Time `json:"last_used_at"`
	ResourceCount  int        `json:"resource_count"`
	WorkspaceCount int        `json:"workspace_count"`
	Unavailable    int        `json:"unavailable_count"`
	ResourceMode   string     `json:"resource_scope_mode"`
	WorkspaceMode  string     `json:"workspace_scope_mode"`
	Status         string     `json:"status"`
	Version        int32      `json:"version"`
}

type PersonalResource struct {
	Current bool `json:"-"`
	PersonalRef
	Tenant      string             `json:"workspace_id"`
	Name        string             `json:"display_name"`
	Workspace   string             `json:"workspace_name"`
	Available   bool               `json:"available"`
	Reason      *string            `json:"reason"`
	Parent      *string            `json:"parent_app_id"`
	Deployments []PersonalResource `json:"app_deployments"`
}

type PersonalWorkspace struct {
	ID        string  `json:"workspace_id"`
	Name      string  `json:"display_name"`
	Available bool    `json:"available"`
	Reason    *string `json:"reason"`
	Role      *string `json:"role"`
}

type PersonalDetails struct {
	Token      PersonalToken       `json:"token"`
	Resources  []PersonalResource  `json:"resources"`
	Workspaces []PersonalWorkspace `json:"workspaces"`
}

type PersonalFilter struct {
	Kind, Keyword  string
	Limit          int
	Wanted         []string
	RBAC           bool
	Apps, Datasets Visibility
}

type PersonalStore interface {
	PersonalCreationByKey(ctx context.Context, account, key, fingerprint string) (string, error)
	CreatePersonal(ctx context.Context, account string, in PersonalCreation, visible []PersonalResource) (PersonalDetails, bool, error)
	UpdatePersonal(ctx context.Context, account, token string, in PersonalChange, visible []PersonalResource) (PersonalDetails, error)
	PersonalPage(context.Context, string, string, int, int) ([]PersonalDetails, int64, error)
	RevokePersonal(context.Context, string, string) error
}
