package adapter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

func NewMCPMetadataFetcher() domain.ClientMetadataFetcher {
	client := outbound.NewClient(5 * time.Second)
	return mcpMetadataFetcher(client)
}

func mcpMetadataFetcher(client *http.Client) domain.ClientMetadataFetcher {
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return func(ctx context.Context, address string) ([]byte, error) {
		return fetchMCPMetadata(ctx, client, address)
	}
}

func fetchMCPMetadata(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, errors.New("invalid metadata URL")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("client metadata unavailable")
	}
	return io.ReadAll(io.LimitReader(resp.Body, domain.ClientMetadataLimit+1))
}
