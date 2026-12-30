package connection

import "errors"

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
