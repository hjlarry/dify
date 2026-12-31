package crypto_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	platform "github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestRotationJWKS(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	secret := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	old, err := platform.NewRS256Signer("previous", secret, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"keys": old.PublicKeys()})
	prior := string(raw)
	for _, bad := range []string{`{}`, `{"keys":null}`, strings.Replace(prior, "previous", "current", 1), strings.Replace(prior, `"use"`, `"d":"private","use"`, 1), strings.Replace(prior, "RS256", "HS256", 1)} {
		if _, err = platform.NewRS256Signer("current", secret, bad); err == nil {
			t.Fatal("invalid rotation accepted")
		}
	}
	signer, err := platform.NewRS256Signer("current", secret, prior)
	if err != nil {
		t.Fatal(err)
	}
	public := signer.PublicKeys()
	if len(public) != 2 || public[0].ID != "current" || public[1].ID != "previous" || public[0].Modulus != base64.RawURLEncoding.EncodeToString(k.N.Bytes()) || public[0].Exponent != "AQAB" {
		t.Fatal("incorrect JWKS")
	}
	public[0].ID = "changed"
	token, err := signer.Sign(map[string]string{"sub": "example"})
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("invalid JWT")
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || string(header) != `{"alg":"RS256","kid":"current","typ":"JWT"}` {
		t.Fatal(err)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || rsa.VerifyPKCS1v15(&k.PublicKey, crypto.SHA256, sum[:], signature) != nil {
		t.Fatal("signature could not be verified")
	}
	raw, err = json.Marshal(map[string]any{"signer": signer})
	if err != nil || string(raw) != `{"signer":{}}` {
		t.Fatal("signer must serialize as an empty object", err)
	}
}
