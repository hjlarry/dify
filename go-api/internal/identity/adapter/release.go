package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

func NewReleaseLookup(endpoint string) domain.ReleaseLookup {
	if endpoint == "" {
		return nil
	}
	client := outbound.NewRequestClient(outbound.Timeouts{Total: 10 * time.Second, Connect: 3 * time.Second, Read: 10 * time.Second, Write: 10 * time.Second})
	return func(ctx context.Context, current string) (domain.Release, error) {
		return lookupRelease(ctx, client, endpoint, current)
	}
}

func lookupRelease(ctx context.Context, client *http.Client, endpoint, current string) (domain.Release, error) {
	var zero domain.Release
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return zero, err
	}
	req.URL.RawQuery = url.Values{"current_version": {current}}.Encode()
	res, err := client.Do(req)
	if err != nil {
		return zero, err
	}
	defer func() { _ = res.Body.Close() }()
	// The release service can send valid metadata even with an error status.
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return zero, err
	}
	var fields map[string]json.RawMessage
	if len(body) > limit || json.Unmarshal(body, &fields) != nil || fields == nil {
		return zero, errors.New("invalid release metadata")
	}
	var release domain.Release
	if v, ok := fields["version"]; ok && json.Unmarshal(v, &release.Version) != nil {
		return zero, errors.New("invalid release version")
	}
	if v, ok := fields["releaseNotes"]; ok {
		var notes *string
		if json.Unmarshal(v, &notes) != nil || notes == nil {
			return zero, errors.New("invalid release notes")
		}
		release.Notes = *notes
	}
	if v, ok := fields["version"]; !ok || string(v) == "null" {
		release.Version = domain.InstalledVersion
	}
	return release, nil
}
