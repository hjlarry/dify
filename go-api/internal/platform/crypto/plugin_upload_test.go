package crypto_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestPluginUploadInteroperability(t *testing.T) {
	p := crypto.Preview{Secret: "preview-test", Timeout: 5 * time.Minute}
	now := time.Unix(1728000000, 0)
	const nonce = "0123456789abcdef0123456789abcdef"
	zero, limit := int64(0), int64(1024)
	// Generated with core.tools.signature._plugin_upload_signature_payload at 1.21.1.
	for _, tc := range []struct {
		role  string
		limit *int64
		sign  string
	}{
		{"", nil, "W8LrvARuyHPbUZc8fNbXMI0EzKcdb9TTwNUHuX4fXn8="},
		{"account", nil, "1FnLFkbdJDK9dL__sOiUUoSoyWUojRm7F9MLESQP91M="},
		{"", &zero, "ER9j-lHiZcarZUUFNuJuVp1J0fPMwUu4DHxa0nNGV6Q="},
		{"end-user", &limit, "s-DLgq6X4DrkmxqGTmO2FbjXirZ6v4exIVrQEY6eDdU="},
	} {
		u := crypto.PluginUpload{Tenant: "12345678-0000-4000-8000-123456789abc", User: "87654321-0000-4000-8000-123456789abc", Role: tc.role, MaxSize: tc.limit, Filename: "报告&计划.pdf", MIME: "application/pdf"}
		if !p.VerifyPluginUpload(u, "1728000000", nonce, tc.sign, now.Add(p.Timeout)) || p.VerifyPluginUpload(u, "1728000000", nonce, tc.sign, now.Add(p.Timeout+time.Second)) {
			t.Fatal(tc.role)
		}
		uri, err := p.PluginUploadURI(u, now)
		parsed, parseErr := url.Parse(uri)
		if err != nil || parseErr != nil || parsed.Host != "" || parsed.Path != "/files/upload/for-plugin" {
			t.Fatal(err, parseErr)
		}
		q := parsed.Query()
		check := func(v crypto.PluginUpload) bool {
			return p.VerifyPluginUpload(v, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), now)
		}
		if !check(u) || q.Has("max_size") != (tc.limit != nil) || q.Has("user_from") != (tc.role != "") {
			t.Fatal("invalid ticket")
		}
		for _, fn := range []func(*crypto.PluginUpload){
			func(x *crypto.PluginUpload) { x.User = x.Tenant }, func(x *crypto.PluginUpload) { x.Filename = "other.pdf" },
			func(x *crypto.PluginUpload) { x.MIME = "text/plain" }, func(x *crypto.PluginUpload) { x.Conversation = x.Tenant },
			func(x *crypto.PluginUpload) { size := int64(2048); x.MaxSize = &size },
		} {
			changed := u
			fn(&changed)
			if check(changed) {
				t.Fatal("ticket accepted changed metadata")
			}
		}
	}
}
