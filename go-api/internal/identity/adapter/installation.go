package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"runtime"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func instancePayload(s domain.Instance, install bool, now time.Time) []byte {
	os, arch := runtime.GOOS, runtime.GOARCH
	switch os {
	case "linux", "darwin", "windows":
	default:
		os = "unknown"
	}
	switch arch {
	case "amd64", "arm64", "arm", "386":
	default:
		arch = "unknown"
	}
	payload := map[string]any{
		"event": "heartbeat", "instance_id": s.ID, "version": domain.InstalledVersion,
		"edition": "COMMUNITY", "deployment_type": "unknown", "schema_version": 1,
		"os": os, "arch": arch, "sent_at": now.UTC().Format(time.RFC3339),
	}
	if install {
		payload["event"] = "install"
		payload["version"] = s.Version
		payload["installed_at"] = s.Setup.UTC().Format(time.RFC3339)
	}
	data, _ := json.Marshal(payload)
	return data
}

func NewInstanceReporter(c config.CommunityTelemetry) domain.ReportInstance {
	if c.Endpoint == "" || c.Timeout <= 0 {
		return nil
	}
	client := &http.Client{Timeout: c.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, s domain.Instance, install bool, now time.Time) bool {
		body := instancePayload(s, install, now)
		for i, url := range []string{c.Endpoint, c.Fallback} {
			if url == "" || i > 0 && url == c.Endpoint || ctx.Err() != nil {
				break
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
			if err != nil {
				return false
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := client.Do(req)
			if err != nil {
				continue
			}
			// Only a transport failure warrants retrying at a second host.
			_ = res.Body.Close()
			return res.StatusCode >= 200 && res.StatusCode < 300
		}
		return false
	}
}
