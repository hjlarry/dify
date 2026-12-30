package adapter

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCreatorsUpload(t *testing.T) {
	c := NewCreators("https://creators.example/prefix/")
	archive := []byte{'P', 'K', 0, 255, '\n'}
	var status, calls int
	var reply string
	c.client.Transport = fetch(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://creators.example/prefix/api/v1/templates/anonymous-upload" || r.Method != "POST" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("upload destination")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || int64(len(raw)) != r.ContentLength {
			t.Fatal("bad length", err)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" || part.FileName() != "app.ifpkg" || part.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatal("bad part", err)
		}
		got, err := io.ReadAll(part)
		if err != nil || !bytes.Equal(got, archive) {
			t.Fatal("archive changed")
		}
		if _, err = reader.NextPart(); err != io.EOF {
			t.Fatal("unexpected parts", err)
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://other.example/"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	for _, tc := range []struct {
		status      int
		reply, want string
	}{
		{201, `{"data":{"claim_code":"a+b& c"}}`, "a+b& c"},
		{200, `{"data":{}}`, ""},
		{200, `{"data":{"claim_code":1}}`, ""},
		{200, `{"data":{"claim_code":"x"}} {}`, ""},
		{307, `{"data":{"claim_code":"x"}}`, ""},
		{503, `internal private detail`, ""},
	} {
		status, reply = tc.status, tc.reply
		before := calls
		got, err := c.Upload(t.Context(), "app.ifpkg", bytes.NewReader(archive), int64(len(archive)))
		if (err == nil) != (tc.want != "") || got != tc.want || calls != before+1 || err != nil && strings.Contains(err.Error(), "private detail") {
			t.Fatal(status, got, err)
		}
	}
	const base = "https://creators.example/prefix?dsl_claim_code=a%2Bb%26+c"
	if c.RedirectURL("a+b& c", "") != base || c.RedirectURL("a+b& c", "a/b?c") != base+"&oauth_code=a%2Fb%3Fc" {
		t.Fatal("redirect URL escaped incorrectly")
	}
}
