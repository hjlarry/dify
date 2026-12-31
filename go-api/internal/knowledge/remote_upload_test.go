package knowledge_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

type remoteUploadSource struct {
	transport.RemoteFiles
	requests []string
}

func (m *remoteUploadSource) Fetch(_ context.Context, source string, _ domain.UploadLimits) (domain.FileInput, error) {
	m.requests = append(m.requests, source)
	return domain.FileInput{Name: "远程.txt", Media: "text/plain", Data: []byte("remote content")}, nil
}

func TestRemoteFileUploadSignature(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	svc := knowledge.Register(nil, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	source := &remoteUploadSource{}
	transport.API{Service: svc, Required: c.Required, Remote: source}.Register(c.Mux)
	c.Start()
	c.Login()
	const path = "remote-files/upload"
	for _, body := range []object{{}, {"url": nil}, {"url": false}} {
		c.JSON("POST", path, body, 422)
	}
	const remote = "https://files.invalid/share/1?item=a%2Fb&item=c"
	got := c.JSON("POST", path, object{"url": remote, "ignored": "extra"}, 201)
	if len(source.requests) != 1 || source.requests[0] != remote {
		t.Fatal(source.requests)
	}
	if len(got) != 8 || got["name"] != "远程.txt" || got["size"] != 14.0 || got["mime_type"] != "text/plain" || got["extension"] != "txt" || got["created_by"] != c.Account || got["created_at"].(float64) <= 0 {
		t.Fatal(got)
	}
	id := got["id"].(string)
	link, err := url.Parse(got["url"].(string))
	if err != nil || !strings.Contains(link.Path, id+"/file-preview") || link.Query().Get("sign") == "" {
		t.Fatal(got, err)
	}
	if data := c.Do("GET", link.RequestURI(), "", nil, 200); string(data) != "remote content" {
		t.Fatal(string(data))
	}
	c.Do("GET", strings.Replace(link.RequestURI(), "sign=", "sign=bad", 1), "", nil, 404)
}
