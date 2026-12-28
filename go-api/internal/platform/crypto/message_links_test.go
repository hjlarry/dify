package crypto

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRenewOwnedMessageLinks(t *testing.T) {
	p := Preview{Secret: "fixture", Timeout: time.Minute}
	id := uuid.NewString()
	now := time.Now()
	old := now.Add(-time.Hour)
	image, _ := p.URI("image", id, true, old)
	tool, _ := p.ToolURI(id, "txt", old)
	base := "https://cdn.example.test"
	for _, link := range []string{image, "https://old.example.test/root" + image, tool} {
		got := p.RenewMessageLinks("图 ["+link+"]("+link+").", base, now)
		prefix := strings.SplitN(strings.TrimPrefix(got, "图 ["), "]", 2)[0]
		if got != "图 ["+prefix+"]("+prefix+")." || !strings.HasPrefix(prefix, base+"/files/") || strings.Contains(prefix, "image-preview") {
			t.Fatal(got)
		}
		u, err := url.Parse(prefix)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if !p.Verify("file", id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), now) || q.Has("as_attachment") != strings.Contains(link, "as_attachment") {
			t.Fatal(prefix)
		}
	}
	for _, link := range []string{"/files/" + id + "/file-preview", image + "&nonce=duplicate", "prefix" + tool, "/" + image, strings.Replace(image, "sign=", "sign=invalid", 1)} {
		if got := p.RenewMessageLinks(link, base, now); got != link {
			t.Fatal(got)
		}
	}
	if got := (Preview{Secret: "rotated"}).RenewMessageLinks(image, base, now); got != image {
		t.Fatal(got)
	}
	u, _ := url.Parse(image)
	q := u.Query()
	if p.Verify("image", id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), now) {
		t.Fatal("expired URL accepted for download")
	}
}
