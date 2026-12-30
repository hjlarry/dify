// Package connection describes the authority a Web visitor gives to a tool.
// Public UI metadata (names, icons and translations) is outside that authority.
package connection

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

var ErrRevisionChanged = errors.New("connection revision changed")
var ErrConfiguration = errors.New("invalid personal connection configuration")

type Requirement struct {
	Node      string   `json:"node_id"`
	Nodes     []string `json:"node_ids"`
	Provider  string   `json:"provider"`
	Tool      string   `json:"tool_name"`
	Purpose   string   `json:"purpose"`
	Methods   []string `json:"allowed_credential_types"`
	OAuthType *string  `json:"oauth_client_type"`
	Title     string   `json:"-"`
}

func (r Requirement) OAuthSource() string {
	if r.OAuthType == nil || !slices.Contains(r.Methods, "oauth2") {
		return ""
	}
	if *r.OAuthType == "custom" {
		return "workspace"
	}
	return "platform"
}

// A missing or disabled client is recorded as a pair of nulls. Enabling
// one, or rotating even a single parameter, changes the contract.
type Client struct {
	Source      string  `json:"source"`
	ID          *string `json:"configuration_id"`
	Fingerprint *string `json:"fingerprint"`
}

func NewClient(source, id, encrypted string) Client {
	c := Client{Source: source}
	if id != "" {
		hash := sha256.Sum256([]byte(encrypted))
		value := hex.EncodeToString(hash[:])
		c.ID, c.Fingerprint = &id, &value
	}
	return c
}

type Provider struct {
	Name     string   `json:"provider"`
	Artifact string   `json:"plugin_unique_identifier"`
	Clients  []Client `json:"oauth_clients"`
}

type Contract struct {
	Tenant       string        `json:"tenant_id"`
	App          string        `json:"app_id"`
	Providers    []Provider    `json:"providers"`
	Requirements []Requirement `json:"requirements"`
}

func ContractFor(tenant, app string, reqs []Requirement) Contract {
	sources := map[string]map[string]bool{}
	for _, r := range reqs {
		if sources[r.Provider] == nil {
			sources[r.Provider] = map[string]bool{}
		}
		if source := r.OAuthSource(); source != "" {
			sources[r.Provider][source] = true
		}
	}
	c := Contract{Tenant: tenant, App: app, Providers: []Provider{}, Requirements: reqs}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		p := Provider{Name: name, Clients: []Client{}}
		for _, src := range slices.Sorted(maps.Keys(sources[name])) {
			p.Clients = append(p.Clients, Client{Source: src})
		}
		c.Providers = append(c.Providers, p)
	}
	return c
}

// Canonical matches the 1.21.1 JSON stored and hashed in PostgreSQL.
// Preserve graph order for the Web UI, including the root node first.
func (c Contract) Canonical() (string, error) {
	c.Providers = append([]Provider{}, c.Providers...)
	for i, p := range c.Providers {
		if p.Name == "" || p.Artifact == "" {
			return "", ErrConfiguration
		}
		p.Clients = append([]Client{}, p.Clients...)
		slices.SortFunc(p.Clients, func(a, b Client) int { return cmp.Compare(a.Source, b.Source) })
		c.Providers[i] = p
	}
	slices.SortFunc(c.Providers, func(a, b Provider) int { return cmp.Compare(a.Name, b.Name) })
	c.Requirements = append([]Requirement{}, c.Requirements...)
	for i, r := range c.Requirements {
		r.Nodes = slices.Sorted(slices.Values(r.Nodes))
		r.Methods = slices.Sorted(slices.Values(r.Methods))
		c.Requirements[i] = r
	}
	slices.SortFunc(c.Requirements, func(a, b Requirement) int { return cmp.Compare(a.Node, b.Node) })
	return pyjson.CompactASCII(c)
}

func (c Contract) Provider(name string) (Provider, bool) {
	for _, p := range c.Providers {
		if p.Name == name {
			return p, true
		}
	}
	return Provider{}, false
}

// Compatible allows a trusted replacement artifact only when all other
// scopes match. In particular trust cannot authorize a different OAuth client.
func (c Contract) Compatible(previous Contract, trusted func(string) bool) bool {
	if previous.Tenant != c.Tenant || previous.App != c.App || len(previous.Providers) != len(c.Providers) {
		return false
	}
	previous.Providers = slices.Clone(previous.Providers)
	for i, p := range previous.Providers {
		current, ok := c.Provider(p.Name)
		if !ok {
			return false
		}
		if current.Artifact != p.Artifact {
			if trusted == nil || !trusted(current.Artifact) {
				return false
			}
			previous.Providers[i].Artifact = current.Artifact
		}
	}
	old, err := previous.Canonical()
	if err != nil {
		return false
	}
	current, err := c.Canonical()
	return err == nil && old == current
}

type Reference struct {
	Node     string `json:"node_id"`
	Revision string `json:"connection_revision"`
}

type RevisionChange struct{ Current string }

func (e *RevisionChange) Error() string { return ErrRevisionChanged.Error() }
func (e *RevisionChange) Unwrap() error { return ErrRevisionChanged }

var ErrCheckUnavailable = errors.New("credential validation temporarily unavailable")

func (c Contract) Projection(name string) (Contract, error) {
	p, ok := c.Provider(name)
	if !ok {
		return Contract{}, ErrRevisionChanged
	}
	return Contract{Tenant: c.Tenant, App: c.App, Providers: []Provider{p}}, nil
}
