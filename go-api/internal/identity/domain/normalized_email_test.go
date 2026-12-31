package domain

import (
	"encoding/json"
	"os"
	"testing"
)

// Keep the published 1.21.1 cases available to other services that create accounts.
// spec: account-email-identity/case-only-variants-are-equivalent
// spec: account-email-identity/consumer-gmail-ignores-dots-tags-and-the-googlemail-domain
// spec: account-email-identity/microsoft-apple-and-proton-domains-ignore-tags
// spec: account-email-identity/other-domains-keep-the-local-part
// spec: account-email-identity/normalization-is-stable
// spec: account-email-identity/dify-produces-every-published-acceptance-case
func TestPublishedAccountEmailVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/account_email_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Input, Expected string }
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("invalid email vectors: %v", err)
	}
	for _, c := range cases {
		got := NormalizedEmail(c.Input)
		if got != c.Expected || NormalizedEmail(got) != got {
			t.Errorf("normalizing %q: got %q, again %q, want %q", c.Input, got, NormalizedEmail(got), c.Expected)
		}
	}
}

func TestNormalizedEmail(t *testing.T) {
	for raw, want := range map[string]string{
		"First.Last+tag@googlemail.com": "firstlast@gmail.com",
		"One.Two+tag@GOOGLEMAIL.COM":    "onetwo@gmail.com",
		"One.Two+tag@corp.example":      "one.two+tag@corp.example",
		"One.Two+tag@outlook.com":       "one.two@outlook.com",
		"One.Two+tag@yahoo.com":         "one.two+tag@yahoo.com",
		"One.Two+tag@mac.com":           "one.two@icloud.com",
		"One.Two_3-Z+tag@PM.ME":         "onetwo3z@pm.me",
		"A@B+tag@gmail.com":             "a@b@gmail.com",
		"ΙΣ@me.com":                     "ις@icloud.com",
		"İNC@example.org":               "i\u0307nc@example.org",
		"NoHost":                        "nohost",
	} {
		if got := NormalizedEmail(raw); got != want {
			t.Errorf("%q got %q want %q", raw, got, want)
		}
	}
}
