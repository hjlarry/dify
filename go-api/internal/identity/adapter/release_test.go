package adapter

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestReleaseLookup(t *testing.T) {
	const current = "1.2+local.1&x=y"
	var payload string
	calls := 0
	client := &http.Client{Transport: challengeTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || len(r.URL.Query()) != 1 || r.URL.Query().Get("current_version") != current || r.Header.Get("Authorization") != "" {
			t.Fatal("incorrect version lookup", r.URL.String())
		}
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	for _, tc := range []struct {
		body, version, notes string
		fails                bool
	}{
		{`{"version":"3","releaseNotes":"News","release_notes":"ignored"}`, "3", "News", false},
		{`{"version":null}`, domain.InstalledVersion, "", false},
		{`{"version":""}`, "", "", false},
		{`{}`, domain.InstalledVersion, "", false},
		{`null`, "", "", true},
		{`{}{}`, "", "", true},
		{`{"version":3}`, "", "", true},
		{`{"releaseNotes":null}`, "", "", true},
		{`{"releaseNotes":"` + strings.Repeat("x", 1<<20) + `"}`, "", "", true},
	} {
		payload = tc.body
		before := calls
		v, err := lookupRelease(t.Context(), client, "https://updates.example.org?old=query", current)
		if calls != before+1 || (err != nil) != tc.fails || v.Version != tc.version || v.Notes != tc.notes {
			t.Fatal(calls, len(tc.body), err)
		}
	}
	if NewReleaseLookup("") != nil {
		t.Fatal("disabled updates made a client")
	}
	if _, err := NewReleaseLookup("http://127.0.0.1:1")(context.Background(), current); err == nil {
		t.Fatal("unexpected local access")
	}
}
