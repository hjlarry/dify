package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// External Agent test previews use a distinct signature domain. The signed
// claims identify a live lease to reauthorize; they never replace that check.
type ExternalPreview struct {
	Kind       string `json:"kind"`
	Tenant     string `json:"tenant_id"`
	Actor      string `json:"actor_id"`
	Agent      string `json:"agent_id"`
	Page       string `json:"page_session_id"`
	Generation int    `json:"expected_generation"`
	Resource   string `json:"resource_id"`
	File       string `json:"file_id"`
}

func (g ExternalPreview) valid() bool {
	if g.Kind != "input" && g.Kind != "output" || g.Page == "" || g.Generation < 1 {
		return false
	}
	for _, v := range []string{g.Tenant, g.Actor, g.Agent, g.Resource, g.File} {
		if uuid.Validate(v) != nil {
			return false
		}
	}
	return true
}

const externalPrefix = "byoa.v1."

func (p Preview) externalSignature(id, stamp, nonce string) string {
	derive := hmac.New(sha256.New, []byte(p.Secret))
	derive.Write([]byte("dify:external-agent:test-file-preview:v1"))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	mac.Write([]byte("byoa-preview:v1|file-preview|" + id + "|" + stamp + "|" + nonce))
	return base64.URLEncoding.EncodeToString(mac.Sum(nil))
}

func (p Preview) ExternalURI(g ExternalPreview, now, end time.Time) (string, time.Time) {
	if p.Secret == "" || !g.valid() || p.Timeout <= 0 {
		return "", time.Time{}
	}
	stamp := min(now.Unix(), end.Add(-p.Timeout).Unix())
	expiry := time.Unix(stamp, 0).Add(p.Timeout).UTC()
	if !expiry.After(now) {
		return "", time.Time{}
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return "", time.Time{}
	}
	nonce := externalPrefix + base64.RawURLEncoding.EncodeToString(raw)
	if len(nonce) > 4096 {
		return "", time.Time{}
	}
	text := strconv.FormatInt(stamp, 10)
	return "/files/" + g.File + "/file-preview?timestamp=" + text + "&nonce=" + nonce + "&sign=" + url.QueryEscape(p.externalSignature(g.File, text, nonce)), expiry
}

func (p Preview) VerifyExternal(id, stamp, nonce, signature string, now time.Time) (ExternalPreview, bool) {
	var claim ExternalPreview
	if p.Secret == "" || len(nonce) > 4096 || !strings.HasPrefix(nonce, externalPrefix) || len(signature) != 44 || uuid.Validate(id) != nil {
		return claim, false
	}
	timestamp, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || timestamp > now.Unix() || timestamp <= now.Add(-p.Timeout).Unix() || !hmac.Equal([]byte(signature), []byte(p.externalSignature(id, stamp, nonce))) {
		return claim, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(nonce, externalPrefix))
	if err != nil || json.Unmarshal(raw, &claim) != nil || claim.File != id || !claim.valid() {
		return ExternalPreview{}, false
	}
	return claim, true
}
