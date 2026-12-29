package crypto

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
)

type PublicJWK struct {
	ID        string `json:"kid"`
	Algorithm string `json:"alg"`
	Type      string `json:"kty"`
	Use       string `json:"use"`
	Modulus   string `json:"n"`
	Exponent  string `json:"e"`
}

type RS256Signer struct {
	private *rsa.PrivateKey
	keys    []PublicJWK
}

var ErrSigningKey = errors.New("invalid JWT signing configuration")

func NewRS256Signer(id string, privatePEM []byte, previous string) (*RS256Signer, error) {
	id = strings.TrimSpace(id)
	key, err := ParseRSAPrivateKeyPEM(privatePEM)
	if err != nil || id == "" || key.N.BitLen() < 2048 {
		return nil, ErrSigningKey
	}
	encode := base64.RawURLEncoding.EncodeToString
	public := PublicJWK{ID: id, Algorithm: "RS256", Type: "RSA", Use: "sig", Modulus: encode(key.N.Bytes()), Exponent: encode(big.NewInt(int64(key.E)).Bytes())}
	s := &RS256Signer{private: key, keys: []PublicJWK{public}}
	if previous == "" {
		return s, nil
	}
	var old struct {
		Keys []PublicJWK `json:"keys"`
	}
	d := json.NewDecoder(strings.NewReader(previous))
	d.DisallowUnknownFields()
	if !json.Valid([]byte(previous)) || d.Decode(&old) != nil || old.Keys == nil || len(old.Keys) > 2 {
		return nil, ErrSigningKey
	}
	seen := map[string]bool{id: true}
	for _, k := range old.Keys {
		k.ID = strings.TrimSpace(k.ID)
		if k.ID == "" || seen[k.ID] || k.Type != "RSA" || k.Use != "sig" || k.Algorithm != "RS256" {
			return nil, ErrSigningKey
		}
		n, nerr := base64.RawURLEncoding.DecodeString(k.Modulus)
		e, eerr := base64.RawURLEncoding.DecodeString(k.Exponent)
		exponent := new(big.Int).SetBytes(e)
		if nerr != nil || eerr != nil || len(n) < 256 || len(n) > 2048 || n[0] == 0 || n[len(n)-1]&1 == 0 || exponent.BitLen() > 31 || exponent.Int64() < 3 || exponent.Bit(0) == 0 {
			return nil, ErrSigningKey
		}
		seen[k.ID] = true
		s.keys = append(s.keys, k)
	}
	return s, nil
}

func (s *RS256Signer) PublicKeys() []PublicJWK { return slices.Clone(s.keys) }

func (s *RS256Signer) Sign(claims any) (string, error) {
	if s == nil || s.private == nil {
		return "", ErrSigningKey
	}
	header, err := json.Marshal(map[string]string{"alg": "RS256", "kid": s.keys[0].ID, "typ": "JWT"})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	input := encode(header) + "." + encode(body)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.private, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return input + "." + encode(signature), nil
}
