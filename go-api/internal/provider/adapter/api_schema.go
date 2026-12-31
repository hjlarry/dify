package adapter

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// FetchAPISchema uses the same destination and redirect checks as tool calls.
func FetchAPISchema(ctx context.Context, target string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", domain.ErrInvalid
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	client := outbound.NewClient(10 * time.Second)
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return "", domain.ErrInvalid
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", domain.ErrInvalid
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return "", domain.ErrInvalid
	}
	return string(b), nil
}
