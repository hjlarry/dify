package domain

import "testing"

func TestNormalizedEmail(t *testing.T) {
	for raw, want := range map[string]string{
		"One.Two+tag@GOOGLEMAIL.COM": "onetwo@gmail.com",
		"One.Two+tag@corp.example":   "one.two+tag@corp.example",
		"One.Two+tag@outlook.com":    "one.two@outlook.com",
		"One.Two+tag@yahoo.com":      "one.two+tag@yahoo.com",
		"One.Two+tag@mac.com":        "one.two@icloud.com",
		"One.Two_3-Z+tag@PM.ME":      "onetwo3z@pm.me",
		"A@B+tag@gmail.com":          "a@b@gmail.com",
		"ΙΣ@me.com":                  "ις@icloud.com",
		"İNC@example.org":            "i\u0307nc@example.org",
		"NoHost":                     "nohost",
	} {
		if got := NormalizedEmail(raw); got != want {
			t.Errorf("%q got %q want %q", raw, got, want)
		}
	}
}
