package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/document"
)

func TestWebReaderArticle(t *testing.T) {
	// Reference outputs from get_url's non-JavaScript parser.
	for _, tc := range []struct{ html, title, content string }{
		{`<html><head><title>Test Title</title><meta name="author" content="Lin"/></head><body><article><h1>Headline</h1><p>Hello <b>world</b>!</p><p>Details</p></article></body></html>`, "Test Title", "Test Title\nHeadline\nHello world!\nDetails"},
		{"<h1>你好</h1><div>simple<br/>test</div>", "", "你好\nsimple test"},
		{"<title>x</title><script>text</script><nav>Menu</nav><main><p>Hello &amp; goodbye</p><ul><li>item1</li><li>item2</li></ul><p>2 < 3 </p></main><footer>Footer</footer>", "x", "x\nHello & goodbye\n* item1, * item2,\n2 < 3\nFooter"},
		{`<title>Test</title><meta property="og:title" content="Other"><p>Row</p>`, "Other", "Test\nRow"},
		{"<table><tr><th>n</th><th>v</th></tr><tr><td>a</td><td>4</td></tr></table>", "", "n\nv\na\n4"},
		{"<p>1</p><div><span>two</span><span>words</span></div><span>three</span>", "", "1\ntwowords\nthree"},
		{"<script>hidden</script><nav>links</nav>", "", ""},
	} {
		text, err := articleText(t.Context(), strings.NewReader(tc.html))
		want := ""
		if tc.content != "" {
			want = "\nTITLE: " + tc.title + "\nAUTHOR: \nTEXT:\n\n" + tc.content + "\n"
		}
		if err != nil || text != want {
			t.Errorf("got %q, want %q, error %v", text, want, err)
		}
	}
}

func TestWebReaderRequests(t *testing.T) {
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		head := r.Method == http.MethodHead
		if !head {
			gets.Add(1)
		}
		agent := "Dify-test"
		if !head && (r.URL.Path == "/file" || r.URL.Path == "/json") {
			agent = webReaderAgent
		}
		if r.UserAgent() != agent {
			t.Error(r.URL, r.UserAgent())
		}
		switch r.URL.Path {
		case "/forbidden":
			if head {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte("<p>readable</p>"))
		case "/missing":
			w.WriteHeader(404)
		case "/gone":
			if head {
				w.Header().Set("Content-Type", "text/html")
				return
			}
			w.WriteHeader(410)
		case "/media":
			w.Header().Set("Content-Type", "image/png")
		case "/large":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "8388609")
		case "/file":
			w.Header().Set("Content-Disposition", `attachment; filename="note%2Etxt"`)
			if !head {
				_, _ = w.Write([]byte("hello"))
			}
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`["world"]`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
			_, _ = w.Write([]byte("<p>caf\xe9</p>"))
		}
	}))
	defer server.Close()
	read := func(path string) (string, error) {
		return readWebPage(t.Context(), server.Client(), server.URL+path, "Dify-test")
	}
	for path, want := range map[string]string{
		"/forbidden": "\nTITLE: \nAUTHOR: \nTEXT:\n\nreadable\n",
		"/latin":     "\nTITLE: \nAUTHOR: \nTEXT:\n\ncafé\n",
		"/missing":   "URL returned status code 404.", "/gone": "URL returned status code 410.",
		"/media": "Unsupported content-type [image/png] of URL.", "/file": "hello",
	} {
		if got, err := read(path); err != nil || got != want {
			t.Errorf("%s got %q want %q %v", path, got, want, err)
		}
	}
	if got, err := read("/json"); err != nil || !strings.Contains(got, "world") {
		t.Fatal(got, err)
	}
	if _, err := read("/large"); !errors.Is(err, document.ErrSize) {
		t.Fatal(err)
	}
	if _, err := readWebPage(t.Context(), webReaderClient, server.URL, ""); err == nil {
		t.Fatal("local target reached")
	}
	from, _ := http.NewRequestWithContext(t.Context(), "GET", "https://example.test", nil)
	to, _ := http.NewRequestWithContext(t.Context(), "GET", "http://example.test", nil)
	if webReaderClient.CheckRedirect(to, []*http.Request{from}) == nil {
		t.Fatal("accepted downgrade")
	}
	if gets.Load() != 6 {
		t.Fatal(gets.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readWebPage(ctx, server.Client(), server.URL, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
