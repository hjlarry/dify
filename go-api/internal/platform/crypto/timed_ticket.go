package crypto

import (
	"bytes"
	"compress/zlib"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Dify 1.21.1 uses the itsdangerous default signer.
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

var (
	ErrTicket        = errors.New("invalid signed ticket")
	ErrTicketExpired = errors.New("signed ticket expired")
)

const maxTicketPayload = 6 << 10

// URLSafeTimedSerializer defaults to django-concat key derivation.
// The caller must choose the salt from a fixed set, never from input.
func (p Preview) ticketSignature(salt, body string) string {
	key := sha1.Sum([]byte(salt + "signer" + p.Secret))
	mac := hmac.New(sha1.New, key[:])
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// SealTicket writes the uncompressed variant. Both variants are accepted
// on read so links can be used across a rolling upgrade.
func (p Preview) SealTicket(salt string, payload []byte, now time.Time) (string, error) {
	if salt == "" || p.Secret == "" || p.Timeout <= 0 || len(payload) == 0 || len(payload) > maxTicketPayload || now.Unix() <= 0 {
		return "", ErrTicket
	}
	stamp := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
	encode := base64.RawURLEncoding.EncodeToString
	body := encode(payload) + "." + encode(bytes.TrimLeft(stamp, "\x00"))
	return body + "." + p.ticketSignature(salt, body), nil
}

func (p Preview) OpenTicket(salt, ticket string, now time.Time) ([]byte, error) {
	if salt == "" || p.Secret == "" || p.Timeout <= 0 || len(ticket) > 12<<10 {
		return nil, ErrTicket
	}
	end := strings.LastIndexByte(ticket, '.')
	if end < 1 || !hmac.Equal([]byte(ticket[end+1:]), []byte(p.ticketSignature(salt, ticket[:end]))) {
		return nil, ErrTicket
	}
	pos := strings.LastIndexByte(ticket[:end], '.')
	if pos < 1 {
		return nil, ErrTicket
	}
	decode := base64.RawURLEncoding.DecodeString
	raw, err := decode(ticket[pos+1 : end])
	if err != nil || len(raw) == 0 || len(raw) > 8 {
		return nil, ErrTicket
	}
	var stamp [8]byte
	copy(stamp[8-len(raw):], raw)
	issued := int64(binary.BigEndian.Uint64(stamp[:]))
	if issued <= 0 || issued > now.Unix() || now.Unix()-issued > int64(p.Timeout/time.Second) {
		return nil, ErrTicketExpired
	}
	text, compressed := strings.CutPrefix(ticket[:pos], ".")
	data, err := decode(text)
	if err != nil {
		return nil, ErrTicket
	}
	if compressed {
		r, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, ErrTicket
		}
		defer func() { _ = r.Close() }()
		data, err = io.ReadAll(io.LimitReader(r, maxTicketPayload+1))
		if err != nil {
			return nil, ErrTicket
		}
	}
	if len(data) == 0 || len(data) > maxTicketPayload {
		return nil, ErrTicket
	}
	return data, nil
}
