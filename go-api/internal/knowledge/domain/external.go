package domain

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const HiddenKey = "[__HIDDEN__]"

var (
	ErrTemplate   = identity.Reject(404, "not_found", "API template not found.")
	ErrKeyChanged = identity.Reject(409, "conflict", "API template credentials changed while the update was being validated. Please retry.")
	ErrHitTesting = identity.Reject(500, "internal_server_error", "Internal Server Error")
)

type ExternalSettings struct {
	Endpoint string `json:"endpoint"`
	Key      string `json:"api_key"`
}

func (s ExternalSettings) URL() (*url.URL, error) {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || u.RawQuery != "" || u.Fragment != "" {
		return nil, Invalid("Invalid external knowledge endpoint.")
	}
	if u.Port() != "" {
		n, err := strconv.Atoi(u.Port())
		if err != nil || n <= 0 || n > 65535 {
			return nil, Invalid("Invalid external knowledge endpoint.")
		}
	}
	return u, nil
}
func (s ExternalSettings) Reuse(prev ExternalSettings) (ExternalSettings, error) {
	a, err := s.URL()
	if err != nil {
		return s, err
	}
	b, err := prev.URL()
	if err != nil || b.Scheme != a.Scheme || !strings.EqualFold(a.Host, b.Host) || prev.Key == "" || prev.Key == HiddenKey {
		return s, Invalid("api_key is required")
	}
	s.Key = prev.Key
	return s, nil
}

type ExternalRequest struct {
	Settings    ExternalSettings `json:"-"`
	KnowledgeID string
	Query       string
	Retrieval   Object
	Filters     Object
}

type ExternalRecord struct {
	Content  string   `json:"content"`
	Title    *string  `json:"title"`
	Score    *float64 `json:"score"`
	Metadata Object   `json:"metadata"`
}
type ExternalGateway interface {
	Check(context.Context, ExternalSettings) error
	Retrieve(context.Context, ExternalRequest) ([]ExternalRecord, error)
}
