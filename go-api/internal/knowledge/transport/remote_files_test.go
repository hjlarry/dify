package transport

import (
	"net/http/httptest"
	"testing"
)

func TestRemoteURI(t *testing.T) {
	for _, tc := range []struct{ url, query, want string }{
		{"https%3A%2F%2Fexample.org%2Fa", "p=1&p=2", "https://example.org/a?p=1&p=2"},
		{"https://example.org/a?x=1", "k=b%3Dc", "https://example.org/a?x=1&k=b%3Dc"},
		{"https://example.org/a?x=1&", "page=2", "https://example.org/a?x=1&page=2"},
		{"https://example.org/a?", "", "https://example.org/a?"},
	} {
		r := httptest.NewRequest("GET", "/remote-files/", nil)
		r.SetPathValue("uri", tc.url)
		r.URL.RawQuery = tc.query
		if got := remoteURI(r); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
