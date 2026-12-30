package domain

import (
	"strings"
	"testing"
)

func TestFileGrantLimits(t *testing.T) {
	const now int64 = 1800000000
	r := FileGrantRequest{Subject: strings.Repeat("文", 255) + "A", Scopes: []string{"upload"}, TTL: 7200}
	session, name := r.Session()
	r.Subject = strings.Repeat("文", 255) + "B"
	key, external := r.Session()
	if session == key || len(key) != 43 || external != name || name != strings.Repeat("文", 255) {
		t.Fatal("wrong subject normalization")
	}
	check := func(want int64) {
		t.Helper()
		got, err := r.Expiry(now)
		if got != want || (err == nil) != (want > 0) {
			t.Fatal(got, err, want)
		}
	}
	check(now + 7200)
	r.TTL++
	check(0)
	deadline := now + 86400
	r.Deadline = &deadline
	check(0)
	r.Scopes = []string{"produce", "resolve"}
	r.TTL = 86700
	check(now + 86700)
	r.TTL++
	check(0)
	r.TTL = 3600
	deadline++
	check(0)
	deadline = now
	check(0)
	deadline++
	check(now + 301)
	r.TTL = 1
	check(now + 1)
	r.Files = make([]GrantFileRef, 99)
	r.Optional = make([]GrantFileRef, 1)
	check(now + 1)
	r.Files = append(r.Files, GrantFileRef{})
	check(0)
	r.Files = nil
	for _, s := range []string{"", "  ", "u\x00ser"} {
		r.Subject = s
		check(0)
	}
}
