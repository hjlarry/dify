package crypto

import (
	"errors"
	"strings"
	"testing"
)

func TestPersonalTokenCompatibility(t *testing.T) {
	const key = "isolated-pat-fixture"
	const id = "00000000-0000-7000-8000-000000000002"
	const owner = "00000000-0000-7000-8000-000000000003"
	// Pinned 1.21.1 PersonalAccessTokenService._secret_digest, synthetic input.
	secret := "dpat_00000000000070008000000000000002_" + strings.Repeat("a", 43)
	const digest = "c16ff1a091212bced3ef54ee6cd67ccd82554f47a6fee767ba287e7877dc6d3d"
	if PersonalID(secret) != id || !VerifyPersonal(key, id, owner, secret, digest) {
		t.Fatal("incompatible personal credential")
	}
	if VerifyPersonal(key, id, id, secret, digest) || VerifyPersonal(key, owner, owner, secret, digest) || VerifyPersonal("", id, owner, secret, digest) || VerifyPersonal("changed", id, owner, secret, digest) {
		t.Fatal("binding ignored")
	}
	for _, bad := range []string{"", secret[1:], secret + "x", strings.Replace(secret, "0000", "xxxx", 1), strings.Replace(secret, "dpat_", "dpat-", 1)} {
		if PersonalID(bad) != "" || VerifyPersonal(key, id, owner, bad, digest) {
			t.Fatal("accepted malformed credential")
		}
	}
	if _, _, _, err := IssuePersonal("", owner); !errors.Is(err, ErrPersonalKey) {
		t.Fatal("missing signing key")
	}
	newID, issued, stored, err := IssuePersonal(key, owner)
	if err != nil || !VerifyPersonal(key, newID, owner, issued, stored) || len(stored) != 64 || len(issued) != len(secret) || issued == secret || newID[14] != '7' {
		t.Fatal("issue and verify", err)
	}
}
