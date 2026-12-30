package crypto

import (
	"errors"
	"testing"
	"time"
)

func TestSharedJWT(t *testing.T) {
	now := time.Unix(1222333333, 0)
	claims := map[string]any{"name": "张"}
	token, err := IssueSharedJWT(claims, "local", "callback", now, time.Minute)
	if err != nil || len(claims) != 1 {
		t.Fatal(err)
	}
	if got, err := VerifySharedJWT(token, "local", "callback", now.Add(59*time.Second)); err != nil || got["name"] != "张" {
		t.Fatal(err)
	}
	if _, err := VerifySharedJWT(token, "local", "callback", now.Add(time.Minute)); !errors.Is(err, ErrExpiredJWT) {
		t.Fatal(err)
	}
	if _, err := VerifySharedJWT(token, "local", "approval", now); err == nil {
		t.Fatal("wrong audience")
	}
	if _, err := VerifySharedJWT(token, "other", "callback", now); err == nil {
		t.Fatal("wrong deployment")
	}
	if _, err := VerifyHS256JWT(token, "local", now); err == nil {
		t.Fatal("shared assertion accepted as account token")
	}
	claims["aud"] = "callback"
	if _, err := IssueSharedJWT(claims, "local", "callback", now, time.Minute); err == nil {
		t.Fatal("reserved field")
	}
	for _, kid := range []string{"", sharedKeyID, "old"} {
		if kid == sharedKeyID {
			delete(claims, "exp")
		} else {
			claims["exp"] = now.Add(time.Minute).Unix()
		}
		signed, err := issueHS256(claims, "local", kid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := VerifySharedJWT(signed, "local", "callback", now); err == nil {
			t.Fatal("incomplete credential")
		}
	}
}

func TestAudienceJWT(t *testing.T) {
	now := time.Unix(1780000000, 0)
	sign := func(payload map[string]any) string {
		t.Helper()
		v, err := IssueHS256JWT(payload, "test")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	token := sign(map[string]any{"aud": "one", "exp": now.Unix() + 1})
	if _, err := VerifyAudienceJWT(token, "test", "one", now); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyHS256JWT(token, "test", now); err == nil {
		t.Fatal("audience-bound token accepted as a passport")
	}
	if _, err := VerifySharedJWT(token, "test", "one", now); err == nil {
		t.Fatal("missing key ID accepted for a shared exchange")
	}
	if _, err := VerifyAudienceJWT(token, "test", "one", now.Add(time.Second)); !errors.Is(err, ErrExpiredJWT) {
		t.Fatal(err)
	}
	for _, tc := range []struct{ token, key, aud string }{
		{token, "wrong", "one"}, {token, "test", "two"}, {token, "test", ""}, {token, "", "one"},
		{sign(map[string]any{"aud": "one"}), "test", "one"},
		{sign(map[string]any{"exp": now.Unix() + 30}), "test", "one"},
	} {
		if _, err := VerifyAudienceJWT(tc.token, tc.key, tc.aud, now); err == nil {
			t.Fatal("accepted missing or mismatched claim")
		}
	}
}
