package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
)

const personalPrefix = "dpat_"

var ErrPersonalKey = errors.New("personal access token signing key unavailable")

// PersonalID is a lookup hint only. VerifyPersonal must match the stored
// digest and owner before the token can authorize anything.
func PersonalID(secret string) string {
	if len(secret) != len(personalPrefix)+32+1+43 || !strings.HasPrefix(secret, personalPrefix) {
		return ""
	}
	raw, entropy, _ := strings.Cut(secret[len(personalPrefix):], "_")
	if len(raw) != 32 || len(entropy) != 43 {
		return ""
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return ""
	}
	return id.String()
}

func personalDigest(key, id, account, secret string) string {
	// All four fields are ASCII. The reference uses compact JSON with this
	// domain separator, binding a credential to both immutable identifiers.
	msg, _ := json.Marshal([4]string{"dify.pat.v1", id, account, secret})
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(msg)
	return hex.EncodeToString(mac.Sum(nil))
}

func IssuePersonal(key, account string) (id, secret, digest string, err error) {
	if key == "" {
		return "", "", "", ErrPersonalKey
	}
	token, err := uuid.NewV7()
	if err != nil {
		return "", "", "", err
	}
	entropy := make([]byte, 32)
	if _, err = rand.Read(entropy); err != nil {
		return "", "", "", err
	}
	id = token.String()
	secret = personalPrefix + hex.EncodeToString(token[:]) + "_" + base64.RawURLEncoding.EncodeToString(entropy)
	return id, secret, personalDigest(key, id, account, secret), nil
}

func VerifyPersonal(key, id, account, secret, digest string) bool {
	if key == "" || id == "" || PersonalID(secret) != id {
		return false
	}
	return hmac.Equal([]byte(digest), []byte(personalDigest(key, id, account, secret)))
}
