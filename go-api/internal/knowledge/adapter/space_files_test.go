package adapter_test

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceFileRequests(t *testing.T) {
	for command, query := range map[string]string{
		"ls":   "path=/sources&cursor=c%2Bd&limit=20",
		"stat": "path=/sources",
		"tree": "path=/sources&cursor=c%2Bd&limit=20&depth=8",
		"find": "path=/sources&cursor=c%2Bd&limit=20&metadataKey=abc&metadataValue=甲&nameContains=a%26b&resourceType=source",
		"grep": "path=/sources&cursor=c%2Bd&limit=20&q=hello+world&timeoutMs=9000",
		"diff": "oldPath=/knowledge/b&newPath=/knowledge/a&mode=word&semantic=false",
		"cat":  "path=/sources&cursor=c%2Bd&limit=20",
	} {
		t.Run(command, func(t *testing.T) {
			want, _ := url.ParseQuery(query + "&consistencyClass=path-consistent")
			const id = "11111111-1111-1111-1111-111111111111"
			c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/prefix/knowledge-spaces/"+id+"/fs/"+command || !reflect.DeepEqual(r.URL.Query(), want) || r.Header.Get("Authorization") != "Bearer short-lived" || r.Header.Get("X-Trace-Id") != "trace" {
					t.Errorf("invalid %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/vnd.api+json")
				_, _ = io.WriteString(w, `{"ok":true}`)
			}, time.Second)
			f := domain.SpaceFileQuery{Command: command, Path: "/sources", Limit: 20, Depth: 8, Cursor: "c+d", Mode: "word", Consistency: "path-consistent", Text: "hello world", TimeoutMS: 9000, MetadataKey: "abc", MetadataValue: "甲", NameContains: "a&b", ResourceType: "source", OldPath: "/knowledge/b", NewPath: "/knowledge/a"}
			g.Space, g.Operation = id, domain.FileOperation(command)
			if _, err := c.ReadFiles(t.Context(), g, f); !errors.Is(err, domain.ErrSpaceDenied) {
				t.Fatalf("accepted MCP grant: %v", err)
			}
			g.Connection, g.OpenFiles = "", true
			if got, err := c.ReadFiles(t.Context(), g, f); err != nil || got["ok"] != true {
				t.Fatal(got, err)
			}
			f.Command = "open"
			if _, err := c.ReadFiles(t.Context(), g, f); !errors.Is(err, domain.ErrSpaceDenied) {
				t.Fatal(err)
			}
			f.Command = command
			f.Consistency = strings.Repeat("字", 2000)
			if _, err := c.ReadFiles(t.Context(), g, f); !errors.Is(err, domain.SpaceRejection(413)) {
				t.Fatal(err)
			}
		})
	}
}

func TestSpaceFileFailures(t *testing.T) {
	for _, tt := range []struct {
		code  int
		media string
		want  error
	}{
		{404, "text/html", domain.ErrRetrieval}, {404, "application/json", domain.SpaceRejection(404)},
		{403, "text/plain", domain.SpaceRejection(403)}, {503, "application/json", domain.SpaceRejection(503)},
		{500, "application/json", domain.ErrRetrieval}, {200, "application/json", domain.ErrRetrieval},
	} {
		c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tt.media)
			w.WriteHeader(tt.code)
			if tt.code == 200 {
				_, _ = io.WriteString(w, `{"data":"`+strings.Repeat("a", 256<<10)+`"}`)
				return
			}
			_, _ = io.WriteString(w, `{"error":"sensitive"}`)
		}, time.Second)
		g.OpenFiles, g.Connection, g.Operation = true, "", domain.FileOperation("stat")
		if _, err := c.ReadFiles(t.Context(), g, domain.SpaceFileQuery{Command: "stat", Path: "/knowledge"}); !errors.Is(err, tt.want) {
			t.Fatal(tt.code, err)
		}
	}
}
