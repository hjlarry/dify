package adapter

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type challengeTransport func(*http.Request) (*http.Response, error)

func (f challengeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTurnstile(t *testing.T) {
	v := NewTurnstile(" secret ", " , .Example.Org. , login.example.net , ")
	var reply string
	calls := 0
	v.client.Transport = challengeTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != siteVerify || r.Method != "POST" || r.ParseForm() != nil || len(r.PostForm) != 3 || r.PostForm.Get("secret") != "secret" || r.PostForm.Get("response") != "proof" || r.PostForm.Get("remoteip") != "192.0.2.2" {
			t.Fatal("unexpected verification request")
		}
		status := 200
		h := make(http.Header)
		if reply == "redirect" {
			status = 307
			h.Set("Location", "https://unexpected.invalid")
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	})
	denied, down := domain.ErrHumanVerification, domain.ErrVerificationUnavailable
	verify := func(token string, want error) {
		t.Helper()
		if err := v.Verify(t.Context(), token, "192.0.2.2", "signin_code"); !errors.Is(err, want) {
			t.Fatal(reply, err)
		}
	}
	verify("  ", denied)
	verify(strings.Repeat("x", 2049), denied)
	if calls != 0 {
		t.Fatal("invalid proof was sent")
	}
	for _, row := range []struct {
		body string
		want error
	}{
		{`{"success":true,"action":"signin_code","hostname":"studio.EXAMPLE.org."}`, nil},
		{`{"success":true,"action":"signin_code","hostname":"login.example.net"}`, nil},
		{`{"success":true,"action":"other","hostname":"example.org"}`, denied},
		{`{"success":true,"action":"signin_code","hostname":"otherexample.org"}`, denied},
		{`{"success":false,"error-codes":["timeout-or-duplicate"]}`, denied},
		{`{"success":false,"error-codes":["bad-request","internal-error"]}`, down},
		{`{"success":false}`, down}, {`{}`, down}, {`not-json`, down}, {"redirect", down},
	} {
		reply = row.body
		verify(" proof ", row.want)
	}
	v.hosts = nil
	verify("proof", down)
	if calls != 10 {
		t.Fatal(calls)
	}
}
