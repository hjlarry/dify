package crypto

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PluginUpload covers the metadata transmitted separately from the multipart
// stream. A nil MaxSize selects the legacy plugin wire format, zero does not.
type PluginUpload struct {
	Tenant, User, Role, Conversation string
	Filename, MIME                   string
	MaxSize                          *int64
}

func (u PluginUpload) valid() bool {
	return uuid.Validate(u.Tenant) == nil && uuid.Validate(u.User) == nil && (u.Role == "" || u.Role == "end-user" || u.Role == "account") &&
		(u.Conversation == "" || uuid.Validate(u.Conversation) == nil) && u.Filename != "" && u.MIME != "" &&
		(u.MaxSize == nil || *u.MaxSize >= 0) && !strings.ContainsAny(u.Filename+u.MIME, "\x00\r\n") &&
		(u.MaxSize != nil || !strings.Contains(u.Filename+u.MIME, "|"))
}

func (p Preview) uploadSignature(u PluginUpload, stamp, nonce string) string {
	mac := hmac.New(sha256.New, []byte(p.Secret))
	if u.MaxSize == nil {
		parts := []string{"upload", u.Filename, u.MIME, u.Tenant, u.User, u.Conversation, stamp, nonce}
		if u.Role != "" {
			parts = append(parts, u.Role)
		}
		mac.Write([]byte(strings.Join(parts, "|")))
	} else {
		var role any
		if u.Role != "" {
			role = u.Role
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"version": 2, "tenant_id": u.Tenant, "user_id": u.User, "user_from": role, "conversation_id": u.Conversation, "filename": u.Filename, "mimetype": u.MIME, "max_size": *u.MaxSize, "timestamp": stamp, "nonce": nonce})
		mac.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	}
	return base64.URLEncoding.EncodeToString(mac.Sum(nil))
}

func (p Preview) PluginUploadURI(u PluginUpload, now time.Time) (string, error) {
	if p.Secret == "" || !u.valid() {
		return "", errors.New("invalid upload request")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	stamp, nonce := strconv.FormatInt(now.Unix(), 10), hex.EncodeToString(raw[:])
	params := url.Values{"timestamp": {stamp}, "nonce": {nonce}, "sign": {p.uploadSignature(u, stamp, nonce)}, "tenant_id": {u.Tenant}, "user_id": {u.User}}
	if u.Role != "" {
		params.Set("user_from", u.Role)
	}
	if u.Conversation != "" {
		params.Set("conversation_id", u.Conversation)
	}
	if u.MaxSize != nil {
		params.Set("max_size", strconv.FormatInt(*u.MaxSize, 10))
	}
	return "/files/upload/for-plugin?" + params.Encode(), nil
}

func (p Preview) VerifyPluginUpload(u PluginUpload, stamp, nonce, sign string, now time.Time) bool {
	if p.Secret == "" || !u.valid() || len(nonce) != 32 {
		return false
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return false
	}
	signedAt, err := strconv.ParseInt(stamp, 10, 64)
	return err == nil && signedAt >= now.Add(-p.Timeout).Unix() && signedAt <= now.Unix()+60 && hmac.Equal([]byte(sign), []byte(p.uploadSignature(u, stamp, nonce)))
}
