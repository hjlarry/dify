package domain

import (
	"net/url"
	"testing"
	"time"
)

func TestLogExportSignature(t *testing.T) {
	f := ExportFile{Tenant: "workspace", Kind: "workflow", Target: "application", Task: "task"}
	now := time.Unix(1770000000, 800000000)
	const sign = "CFMH7I2cMhtGpQwkL8ICvq68LiDwaS13BytBgR1QuyU="
	if !f.Valid("测试", "1770000000", "abc", sign, now) || f.Valid("测试", "01770000000", "abc", sign, now) || f.Valid("测试", "1770000000", "abc", sign, now.Add(time.Second)) {
		t.Fatal("legacy signature or expiry")
	}
	for _, ttl := range []time.Duration{3 * time.Second, 8 * time.Minute} {
		link, err := f.Signed("key", now, ttl)
		if err != nil || link.Expires.Unix() != now.Unix()+int64(min(ttl, time.Minute)/time.Second) {
			t.Fatal(link, err)
		}
		u, err := url.Parse(link.URL)
		if err != nil || u.IsAbs() || u.Path != "/files/log-exports/workflow/task" {
			t.Fatal(u, err)
		}
		q := u.Query()
		if !f.Valid("key", q.Get("expires"), q.Get("nonce"), q.Get("sign"), now) || len(q.Get("nonce")) != 32 {
			t.Fatal(q)
		}
	}
}
