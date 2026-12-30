package connection

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var ErrReconnect = errors.New("OAuth client changed or unavailable")

type ClientRef struct {
	Source        string  `json:"source"`
	Configuration string  `json:"configuration_id"`
	ClientID      *string `json:"client_id"`
	Fingerprint   string  `json:"fingerprint"`
	Artifact      string  `json:"plugin_unique_identifier"`
}

func (c ClientRef) SameCredentials(other ClientRef) bool {
	sameID := c.ClientID == nil && other.ClientID == nil || c.ClientID != nil && other.ClientID != nil && *c.ClientID == *other.ClientID
	return sameID && c.Source == other.Source && c.Configuration == other.Configuration && c.Fingerprint != "" && c.Fingerprint == other.Fingerprint
}

func (c ClientRef) In(p Provider) bool {
	if p.Artifact == "" || p.Artifact != c.Artifact {
		return false
	}
	for _, candidate := range p.Clients {
		if candidate.Source == c.Source && candidate.ID != nil && *candidate.ID == c.Configuration && candidate.Fingerprint != nil && *candidate.Fingerprint == c.Fingerprint {
			return true
		}
	}
	return false
}

var ErrOAuth = errors.New("could not complete OAuth authorization")

type Attempt struct {
	Guest    Guest
	Provider string
	Callback string
	Client   ClientRef
	Digest   string
	Target   *Reference
	Workflow string
	Name     string
	Guard    *Guard
	Revision string
}

func StateDigest(state string) string {
	hash := sha256.Sum256([]byte(state))
	return hex.EncodeToString(hash[:])
}

func CallbackURL(value, providerName string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.RawPath == "" && strings.HasSuffix(u.Path, "/api/connections/oauth/"+providerName+"/callback")
}

func (a Attempt) Valid() bool {
	id, err := provider.ToolID(a.Provider)
	if err != nil || id.String() != a.Provider || a.Client.Artifact == "" || id.Check(a.Client.Artifact) != nil || !CallbackURL(a.Callback, a.Provider) {
		return false
	}
	for _, key := range []string{a.Guest.Tenant, a.Guest.App, a.Guest.User, a.Client.Configuration, a.Revision} {
		if uuid.Validate(key) != nil {
			return false
		}
	}
	if a.Client.Source != "workspace" && a.Client.Source != "platform" {
		return false
	}
	for _, digest := range []string{a.Client.Fingerprint, a.Digest} {
		if b, err := hex.DecodeString(digest); err != nil || len(b) != sha256.Size {
			return false
		}
	}
	if a.Guard != nil {
		return a.Target == nil && a.Workflow == "" && uuid.Validate(a.Guard.ID) == nil && a.Guard.Revision > 0
	}
	return a.Target != nil && a.Target.Node != "" && a.Target.Revision == a.Revision && uuid.Validate(a.Workflow) == nil
}

type Grant struct {
	Sealed  string `json:"-"`
	Expires *int64
	Label   *string
}

type OAuthCheck struct {
	Guard    Guard
	Provider string
	Client   ClientRef
	State    string
	Refresh  Grant
}
