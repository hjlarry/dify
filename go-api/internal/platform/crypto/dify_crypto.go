package crypto

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // Required for in-place compatibility with Dify 1.21.1 PyCryptodome PKCS1_OAEP (SHA-1).
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var (
	hybridPrefix = []byte("HYBRID:")

	ErrInvalidPEM     = errors.New("crypto: invalid PEM key")
	ErrInvalidPayload = errors.New("crypto: invalid encrypted payload")
	ErrInvalidJWT     = errors.New("crypto: invalid jwt")
	ErrJWTSignature   = fmt.Errorf("%w: invalid signature", ErrInvalidJWT)
	ErrExpiredJWT     = errors.New("crypto: jwt expired")
)

// ParseRSAPublicKeyPEM parses PKCS#1 or PKIX RSA public key PEM (matching PyCryptodome RSA.import_key).
func ParseRSAPublicKeyPEM(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, ErrInvalidPEM
	}
	if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pub.(*rsa.PublicKey); ok {
			return rsaPub, nil
		}
		return nil, ErrInvalidPEM
	}
	return x509.ParsePKCS1PublicKey(block.Bytes)
}

// ParseRSAPrivateKeyPEM parses PKCS#1 or PKCS#8 RSA private key PEM (matching PyCryptodome RSA.import_key).
func ParseRSAPrivateKeyPEM(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, ErrInvalidPEM
	}
	if priv, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return priv, nil
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaPriv, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, ErrInvalidPEM
	}
	return rsaPriv, nil
}

// EncryptTokenHybrid encrypts a tenant credential using Dify 1.21.1's exact wire format:
// base64("HYBRID:" || RSA_OAEP_SHA1(aes_key_16B) || nonce_16B || tag_16B || AES_128_EAX(plaintext)).
func EncryptTokenHybrid(plaintext string, pub *rsa.PublicKey) (string, error) {
	aesKey := make([]byte, 16)
	if _, err := rand.Read(aesKey); err != nil {
		return "", err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}

	ciphertext, tag, err := EncryptEAX(aesKey, nonce, []byte(plaintext), nil)
	if err != nil {
		return "", err
	}

	encAESKey, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, pub, aesKey, nil)
	if err != nil {
		return "", err
	}

	raw := make([]byte, 0, len(hybridPrefix)+len(encAESKey)+len(nonce)+len(tag)+len(ciphertext))
	raw = append(raw, hybridPrefix...)
	raw = append(raw, encAESKey...)
	raw = append(raw, nonce...)
	raw = append(raw, tag...)
	raw = append(raw, ciphertext...)
	return base64.StdEncoding.EncodeToString(raw), nil
}

// DecryptToken decrypts a base64-encoded Dify 1.21.1 tenant credential (both HYBRID: and legacy raw RSA-OAEP-SHA1).
func DecryptToken(encoded string, priv *rsa.PrivateKey) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}

	if len(raw) >= len(hybridPrefix) && string(raw[:len(hybridPrefix)]) == string(hybridPrefix) {
		body := raw[len(hybridPrefix):]
		rsaSize := priv.Size()
		if len(body) < rsaSize+32 {
			return "", ErrInvalidPayload
		}
		encAESKey := body[:rsaSize]
		nonce := body[rsaSize : rsaSize+16]
		tag := body[rsaSize+16 : rsaSize+32]
		ciphertext := body[rsaSize+32:]

		aesKey, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, priv, encAESKey, nil)
		if err != nil {
			return "", err
		}
		plain, err := DecryptEAX(aesKey, nonce, ciphertext, tag, nil)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}

	// Legacy non-HYBRID direct RSA-OAEP-SHA1 ciphertext.
	plain, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, priv, raw, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// HashPassword computes Dify 1.21.1's exact PBKDF2-HMAC-SHA256 (10,000 iters) + optional PASSWORD_PEPPER
// and returns base64(lower_hex(dk)), matching api/libs/password.py.
func HashPassword(password string, salt []byte, pepper string) (string, error) {
	dk, err := pbkdf2.Key(sha256.New, password, salt, 10000, 32)
	if err != nil {
		return "", err
	}
	if pepper != "" {
		mac := hmac.New(sha256.New, []byte(pepper))
		mac.Write(dk)
		dk = mac.Sum(nil)
	}
	hexBytes := []byte(strings.ToLower(hex.EncodeToString(dk)))
	return base64.StdEncoding.EncodeToString(hexBytes), nil
}

// VerifyPassword compares a plaintext password against accounts.password & accounts.password_salt.
func VerifyPassword(password, storedPasswordB64, storedSaltB64, pepper string) (bool, error) {
	salt, err := base64.StdEncoding.DecodeString(storedSaltB64)
	if err != nil {
		return false, err
	}
	computedB64, err := HashPassword(password, salt, pepper)
	if err != nil {
		return false, err
	}
	got, err := base64.StdEncoding.DecodeString(computedB64)
	if err != nil {
		return false, err
	}
	want, err := base64.StdEncoding.DecodeString(storedPasswordB64)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// IssueHS256JWT signs a map of JWT claims with HS256 using SECRET_KEY (matching api/libs/passport.py).
func IssueHS256JWT(claims map[string]any, secretKey string) (string, error) {
	return issueHS256(claims, secretKey, "")
}

func issueHS256(claims map[string]any, secretKey, kid string) (string, error) {
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	if kid != "" {
		header["kid"] = kid
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(headerJSON) + "." + enc.EncodeToString(payloadJSON)
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(signingInput))
	sig := enc.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

// VerifyHS256JWT validates an HS256 JWT signature and exp claim (matching api/libs/passport.py).
func VerifyHS256JWT(token, secretKey string, now time.Time) (map[string]any, error) {
	return verifyHS256(token, secretKey, "", "", now)
}

// IssueSharedJWT uses the 1.21.1 shared key identifier. The caller
// supplies only application fields, never the protected time or audience.
func IssueSharedJWT(payload map[string]any, secretKey, audience string, now time.Time, ttl time.Duration) (string, error) {
	if secretKey == "" || audience == "" || ttl < time.Second {
		return "", ErrInvalidJWT
	}
	claims := make(map[string]any, len(payload)+3)
	for k, v := range payload {
		if k == "aud" || k == "exp" || k == "iat" {
			return "", ErrInvalidJWT
		}
		claims[k] = v
	}
	claims["aud"] = audience
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(ttl).Unix()
	return issueHS256(claims, secretKey, sharedKeyID)
}

const sharedKeyID = "dify-shared-v1"

// VerifySharedJWT keeps audience-bound exchanges separate from passports.
func VerifySharedJWT(token, secretKey, audience string, now time.Time) (map[string]any, error) {
	if secretKey == "" || audience == "" {
		return nil, ErrInvalidJWT
	}
	return verifyHS256(token, secretKey, sharedKeyID, audience, now)
}

// VerifyAudienceJWT verifies a dated JWT issued by the local API using
// SECRET_KEY. These tokens carry an audience but no shared service key ID.
func VerifyAudienceJWT(token, secretKey, audience string, now time.Time) (map[string]any, error) {
	if secretKey == "" || audience == "" {
		return nil, ErrInvalidJWT
	}
	return verifyHS256(token, secretKey, "", audience, now)
}

func verifyHS256(token, secretKey, kid, audience string, now time.Time) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidJWT
	}
	enc := base64.RawURLEncoding
	headerBytes, err := enc.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidJWT
	}
	var hdr map[string]any
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr["alg"] != "HS256" || kid != "" && hdr["kid"] != kid {
		return nil, ErrInvalidJWT
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	gotSig, err := enc.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalidJWT
	}
	if subtle.ConstantTimeCompare(gotSig, expectedSig) != 1 {
		return nil, ErrJWTSignature
	}

	payloadBytes, err := enc.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidJWT
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidJWT
	}
	if claims == nil {
		return nil, ErrInvalidJWT
	}
	// Anonymous passports historically have no expiry. For dated credentials,
	// match PyJWT integer seconds including the exact expiration boundary.
	for _, name := range []string{"iat", "nbf", "exp"} {
		raw, ok := claims[name]
		if !ok {
			continue
		}
		var seconds float64
		switch v := raw.(type) {
		case float64:
			seconds = math.Trunc(v)
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return nil, ErrInvalidJWT
			}
			seconds = float64(n)
		default:
			return nil, ErrInvalidJWT
		}
		if name == "exp" {
			if seconds <= float64(now.Unix()) {
				return nil, ErrExpiredJWT
			}
		} else if seconds > float64(now.Unix()) {
			return nil, ErrInvalidJWT
		}
	}
	if audience != "" {
		if claims["aud"] != audience || claims["exp"] == nil {
			return nil, ErrInvalidJWT
		}
	} else if aud := claims["aud"]; aud != nil && aud != "" {
		if list, ok := aud.([]any); !ok || len(list) != 0 {
			return nil, ErrInvalidJWT
		}
	}
	return claims, nil
}
