package contract_test

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"

	platform "github.com/langgenius/dify/go-api/internal/platform/crypto"
)

// Verify the fixed upstream fixture at its issued time, independent of the wall clock.
func (pin artifacts) checkSignature(t *testing.T, policy map[string]capability) {
	var auth struct {
		SchemaVersion, MaxTTLSeconds           int
		ProfileID, Issuer, Audience, TokenKind string
		Active, ProductionReady                bool
		SignatureAlgorithms, RequiredClaims    []string
	}
	var v struct {
		SchemaVersion, TTLSeconds                     int
		ProfileID, Algorithm, Issuer, Audience, Token string
		TestOnly                                      bool
		ProtectedHeader                               map[string]string
		PublicJWK                                     platform.PublicJWK
		Operation                                     capability
		ExpectedClaims                                map[string]any
	}
	pin.load(t, profile, &auth)
	pin.load(t, vector, &v)
	if auth.SchemaVersion != 3 || !auth.Active || !auth.ProductionReady || auth.TokenKind != "jwt" || auth.ProfileID != "dify-capability-v2" ||
		auth.MaxTTLSeconds != 60 || !slices.Equal(auth.SignatureAlgorithms, []string{"RS256"}) || v.SchemaVersion != 2 || !v.TestOnly ||
		v.ProfileID != auth.ProfileID || v.Issuer != auth.Issuer || v.Audience != auth.Audience || v.Algorithm != "RS256" || v.TTLSeconds < 1 || v.TTLSeconds > auth.MaxTTLSeconds {
		t.Fatal("unsupported KnowledgeFS capability profile or test vector")
	}
	parts := strings.Split(v.Token, ".")
	key := v.PublicJWK
	if len(parts) != 3 || key.Type != "RSA" || key.Use != "sig" || key.Algorithm != v.Algorithm || key.Exponent != "AQAB" || key.ID == "" {
		t.Fatal("unexpected capability test key or token")
	}
	decode := func(raw string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	public := rsa.PublicKey{N: new(big.Int).SetBytes(decode(key.Modulus)), E: 65537}
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&public, crypto.SHA256, hash[:], decode(parts[2])); err != nil {
		t.Fatal(err)
	}
	var header map[string]string
	var claims map[string]any
	if json.Unmarshal(decode(parts[0]), &header) != nil || !reflect.DeepEqual(header, v.ProtectedHeader) || header["kid"] != key.ID || header["alg"] != "RS256" || header["typ"] != "JWT" {
		t.Fatal("unexpected protected header")
	}
	if json.Unmarshal(decode(parts[1]), &claims) != nil || !reflect.DeepEqual(claims, v.ExpectedClaims) {
		t.Fatal("unexpected capability claims")
	}
	for _, claim := range auth.RequiredClaims {
		if _, ok := claims[claim]; !ok {
			t.Errorf("missing %s claim", claim)
		}
	}
	op := policy[v.Operation.OperationID]
	iat, issued := claims["iat"].(float64)
	exp, expires := claims["exp"].(float64)
	if !issued || !expires || exp-iat != float64(v.TTLSeconds) || claims["iss"] != v.Issuer || claims["aud"] != v.Audience ||
		op.Method != v.Operation.Method || op.Action != v.Operation.Action || claims["action"] != op.Action {
		t.Fatal("inconsistent test vector binding")
	}
}
