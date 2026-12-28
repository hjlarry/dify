package crypto

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type cryptoVectors struct {
	RSAPublicPEM  string `json:"rsa_public_pem"`
	RSAPrivatePEM string `json:"rsa_private_pem"`
	HybridCases   []struct {
		Plaintext     string `json:"plaintext"`
		CiphertextB64 string `json:"ciphertext_b64"`
	} `json:"hybrid_cases"`
	LegacyRSACase struct {
		Plaintext     string `json:"plaintext"`
		CiphertextB64 string `json:"ciphertext_b64"`
	} `json:"legacy_rsa_case"`
	PasswordCases []struct {
		Password string `json:"password"`
		SaltB64  string `json:"salt_b64"`
		Pepper   string `json:"pepper"`
		HashB64  string `json:"hash_b64"`
	} `json:"password_cases"`
	JWTSecretKey string `json:"jwt_secret_key"`
	JWTValid     string `json:"jwt_valid"`
	JWTExpired   string `json:"jwt_expired"`
}

func TestPythonCryptoParityVectors(t *testing.T) {
	vecPath := filepath.Join("..", "..", "..", "golden", "fixtures", "crypto_vectors.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read crypto_vectors.json: %v (run harness/generate_crypto_vectors.py)", err)
	}
	var v cryptoVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal crypto vectors: %v", err)
	}

	pub, err := ParseRSAPublicKeyPEM([]byte(v.RSAPublicPEM))
	if err != nil {
		t.Fatalf("ParseRSAPublicKeyPEM: %v", err)
	}
	priv, err := ParseRSAPrivateKeyPEM([]byte(v.RSAPrivatePEM))
	if err != nil {
		t.Fatalf("ParseRSAPrivateKeyPEM: %v", err)
	}

	for i, tc := range v.HybridCases {
		got, err := DecryptToken(tc.CiphertextB64, priv)
		if err != nil {
			t.Fatalf("hybrid case %d decrypt failed: %v", i, err)
		}
		if got != tc.Plaintext {
			t.Fatalf("hybrid case %d mismatch: got len=%d want len=%d", i, len(got), len(tc.Plaintext))
		}
		// Verify Go-encrypted token round-trips cleanly.
		reEnc, err := EncryptTokenHybrid(tc.Plaintext, pub)
		if err != nil {
			t.Fatalf("hybrid case %d Go encrypt failed: %v", i, err)
		}
		reDec, err := DecryptToken(reEnc, priv)
		if err != nil || reDec != tc.Plaintext {
			t.Fatalf("hybrid case %d Go roundtrip failed: err=%v", i, err)
		}
	}

	gotLegacy, err := DecryptToken(v.LegacyRSACase.CiphertextB64, priv)
	if err != nil || gotLegacy != v.LegacyRSACase.Plaintext {
		t.Fatalf("legacy RSA decrypt mismatch: got=%q err=%v", gotLegacy, err)
	}

	// Tampered EAX tag must fail authentication.
	tamperedRaw, err := base64.StdEncoding.DecodeString(v.HybridCases[0].CiphertextB64)
	if err != nil {
		t.Fatalf("decode b64: %v", err)
	}
	tamperedRaw[len(tamperedRaw)-1] ^= 0xFF
	if _, err := DecryptToken(base64.StdEncoding.EncodeToString(tamperedRaw), priv); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed on tampered ciphertext, got: %v", err)
	}

	for i, pc := range v.PasswordCases {
		ok, err := VerifyPassword(pc.Password, pc.HashB64, pc.SaltB64, pc.Pepper)
		if err != nil || !ok {
			t.Fatalf("password case %d failed: ok=%v err=%v", i, ok, err)
		}
		bad, err := VerifyPassword(pc.Password+"wrong", pc.HashB64, pc.SaltB64, pc.Pepper)
		if err != nil || bad {
			t.Fatalf("password case %d accepted wrong password", i)
		}
	}

	// The locked Python tokens expire in November 2023 and December 2027.
	fixtureTime := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	claims, err := VerifyHS256JWT(v.JWTValid, v.JWTSecretKey, fixtureTime)
	if err != nil {
		t.Fatalf("VerifyHS256JWT valid token failed: %v", err)
	}
	if claims["sub"] != "Console API Passport" {
		t.Fatalf("unexpected sub claim: %v", claims["sub"])
	}

	if _, err := VerifyHS256JWT(v.JWTExpired, v.JWTSecretKey, fixtureTime); !errors.Is(err, ErrExpiredJWT) {
		t.Fatalf("expected ErrExpiredJWT, got: %v", err)
	}
}

func TestHybridRoundTripFreshKey(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	secret := "sk-live-fresh-key-测试-123"
	enc, err := EncryptTokenHybrid(secret, &priv.PublicKey)
	if err != nil {
		t.Fatalf("EncryptTokenHybrid: %v", err)
	}
	dec, err := DecryptToken(enc, priv)
	if err != nil || dec != secret {
		t.Fatalf("roundtrip mismatch: got=%q err=%v", dec, err)
	}
}
