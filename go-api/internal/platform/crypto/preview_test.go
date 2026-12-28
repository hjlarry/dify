package crypto_test

import (
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"net/url"
	"testing"
	"time"
)

func TestPreviewCompatibility(t *testing.T) {
	const id = "12345678-0000-4000-8000-123456789abc"
	const nonce = "0123456789abcdef0123456789abcdef"
	now := time.Unix(1728000000, 0)
	p := crypto.Preview{Secret: "preview-test", Timeout: 300 * time.Second}
	// HMAC-SHA256 and urlsafe_b64encode from DifyWorkflowFileRuntime.
	for kind, sign := range map[string]string{"file": "Iyj_Wz0ER01u6VKhO8-PzHq2i7hxIIN-Gl4sNLFZMl0=", "image": "NtEa_U_IWA_ocWiWComtBjFpRX3VPEfdzpvdCrcyRKw="} {
		if !p.Verify(kind, id, "1728000000", nonce, sign, now.Add(p.Timeout)) || p.Verify(kind, id, "1728000000", nonce, sign, now.Add(301*time.Second)) || p.Verify(kind, id, "1728000000", nonce+"0", sign, now) {
			t.Fatal(kind)
		}
		uri, err := p.URI(kind, id, true, now)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(uri)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if q.Get("as_attachment") != "true" || !p.Verify(kind, id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), now) {
			t.Fatal(kind)
		}
	}
}
