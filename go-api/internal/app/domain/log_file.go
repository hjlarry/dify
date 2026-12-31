package domain

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const LogCSVContentType = "text/csv; charset=utf-8"

type ExportFile struct {
	Tenant, Kind, Target, Task string
}

type ExportLink struct {
	URL     string    `json:"download_url"`
	Expires time.Time `json:"expires_at"`
}

func (f ExportFile) Filename() string { return f.Kind + "-logs-" + f.Task + ".csv" }

func (f ExportFile) signature(secret, expires, nonce string) string {
	payload := strings.Join([]string{"log-export-file", f.Tenant, f.Kind, f.Target, f.Task, expires, nonce}, "|")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return base64.URLEncoding.EncodeToString(mac.Sum(nil))
}

func (f ExportFile) Signed(secret string, now time.Time, remaining time.Duration) (ExportLink, error) {
	if secret == "" {
		return ExportLink{}, ErrExportUnavailable
	}
	if remaining < time.Second {
		return ExportLink{}, ErrExportMissing
	}
	deadline := now.Add(min(remaining, time.Minute)).UTC().Truncate(time.Second)
	expires := strconv.FormatInt(deadline.Unix(), 10)
	var b [16]byte
	_, _ = rand.Read(b[:])
	nonce := hex.EncodeToString(b[:])
	query := url.Values{"workspace_id": {f.Tenant}, "app_id": {f.Target}, "expires": {expires}, "nonce": {nonce}, "sign": {f.signature(secret, expires, nonce)}}
	return ExportLink{URL: "/files/log-exports/" + f.Kind + "/" + f.Task + "?" + query.Encode(), Expires: deadline}, nil
}

func (f ExportFile) Valid(secret, expires, nonce, sign string, now time.Time) bool {
	deadline, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || deadline < now.Unix() || strconv.FormatInt(deadline, 10) != expires || secret == "" || nonce == "" || sign == "" {
		return false
	}
	return hmac.Equal([]byte(f.signature(secret, expires, nonce)), []byte(sign))
}
