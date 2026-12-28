package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Preview signs ordinary UploadFile links. Scoped agent links have a
// different MAC and need live authorization by their owning service.
type Preview struct {
	Secret  string
	Timeout time.Duration
}

func (p Preview) signature(kind, id, timestamp, nonce string) string {
	mac := hmac.New(sha256.New, []byte(p.Secret))
	mac.Write([]byte(kind + "-preview|" + id + "|" + timestamp + "|" + nonce))
	return base64.URLEncoding.EncodeToString(mac.Sum(nil))
}
func (p Preview) URI(kind, id string, attachment bool, now time.Time) (string, error) {
	if p.Secret == "" || uuid.Validate(id) != nil || kind != "image" && kind != "file" {
		return "", errors.New("invalid preview request")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(raw[:])
	timestamp := strconv.FormatInt(now.Unix(), 10)
	path := "/files/" + id + "/" + kind + "-preview?timestamp=" + timestamp + "&nonce=" + nonce + "&sign=" + url.QueryEscape(p.signature(kind, id, timestamp, nonce))
	if attachment {
		path += "&as_attachment=true"
	}
	return path, nil
}
func (p Preview) Verify(kind, id, timestamp, nonce, signature string, now time.Time) bool {
	stamp, err := strconv.ParseInt(timestamp, 10, 64)
	return err == nil && stamp >= now.Add(-p.Timeout).Unix() && stamp <= now.Unix()+60 && p.authentic(kind, id, timestamp, nonce, signature)
}

func (p Preview) authentic(kind, id, timestamp, nonce, signature string) bool {
	if p.Secret == "" || uuid.Validate(id) != nil || kind != "image" && kind != "file" || nonce == "" || strings.HasPrefix(nonce, "byoa.") {
		return false
	}
	return hmac.Equal([]byte(p.signature(kind, id, timestamp, nonce)), []byte(signature))
}

// ToolURI uses Dify's file-preview MAC and the tool file path. Extensions
// are presentation only. Media type and object key always come from storage.
func (p Preview) ToolURI(id, ext string, now time.Time) (string, error) {
	ext = strings.TrimPrefix(ext, ".")
	if len(ext) == 0 || len(ext) > 64 {
		return "", errors.New("invalid tool file extension")
	}
	for _, c := range ext {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return "", errors.New("invalid tool file extension")
		}
	}
	uri, err := p.URI("file", id, false, now)
	if err != nil {
		return "", err
	}
	_, query, _ := strings.Cut(uri, "?")
	return "/files/tools/" + id + "." + ext + "?" + query, nil
}
