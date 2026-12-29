package crypto

import (
	"errors"
	"testing"
	"time"
)

func TestLegacyAnonymousPassport(t *testing.T) {
	// Issued by the pinned API's PyJWT using synthetic identifiers and a test key.
	const token = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiI3ZWE1YTAwOC1hMTU4LTQ1NDQtYWJjYi00ODA0NGU1NTY4NDciLCJzdWIiOiJXZWIgQVBJIFBhc3Nwb3J0IiwiYXBwX2lkIjoiN2VhNWEwMDgtYTE1OC00NTQ0LWFiY2ItNDgwNDRlNTU2ODQ3IiwiYXBwX2NvZGUiOiJxcnNfZGVtbyIsImVuZF91c2VyX2lkIjoiYjgwYWIyNWEtMDkxOS00ODIzLTgyNWYtMTVhZTFjNTNlNmJmIn0.hczPWqwjgVMU4262tOuiCCEPlKVPw4LCtVHgqHN2GQM"
	const key = "local-compatibility-passport-fixture-2026"
	now := time.Unix(1234, 0)
	payload, err := VerifyHS256JWT(token, key, now)
	if err != nil || payload["app_code"] != "qrs_demo" || payload["iss"] != payload["app_id"] || payload["sub"] != "Web API Passport" || payload["exp"] != nil {
		t.Fatal(payload, err)
	}
	if _, err = VerifyHS256JWT(token, "other-key", now); !errors.Is(err, ErrJWTSignature) || !errors.Is(err, ErrInvalidJWT) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		value any
		want  error
	}{
		{"exp", 1234, ErrExpiredJWT}, {"exp", "1233", ErrExpiredJWT}, {"exp", "1235", nil}, {"exp", 1234.9, ErrExpiredJWT},
		{"exp", "soon", ErrInvalidJWT}, {"exp", nil, ErrInvalidJWT}, {"iat", 1235, ErrInvalidJWT}, {"nbf", 1234, nil}, {"nbf", 1235, ErrInvalidJWT},
		{"aud", []string{"different"}, ErrInvalidJWT},
	} {
		tok, err := IssueHS256JWT(map[string]any{tc.name: tc.value}, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = VerifyHS256JWT(tok, key, now); !errors.Is(err, tc.want) {
			t.Fatal(tc, err)
		}
	}
}
