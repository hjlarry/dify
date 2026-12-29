package adapter

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"

	"github.com/aperturerobotics/jacobsa-crypto/siv"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Match the existing temporary-plan envelope. All four associated-data
// components are separate SIV inputs, including the original launch ID.
func captureScope(secret, tenant, launch string, v domain.TemporaryPlan) ([]byte, [][]byte, error) {
	if secret == "" || !domain.CallUUID(tenant) || !domain.CallUUID(launch) || !domain.CallUUID(v.Snapshot) || v.Kind == "" || v.Data == nil {
		return nil, nil, domain.ErrCallCapture
	}
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write([]byte("dify:agent-call:temporary-configuration:v1"))
	return mac.Sum(nil), [][]byte{[]byte(tenant), []byte(launch), []byte(v.Snapshot), []byte(v.Kind)}, nil
}

func SealTemporaryPlan(secret, tenant, launch string, v domain.TemporaryPlan) (*domain.TemporaryPlan, error) {
	key, scope, err := captureScope(secret, tenant, launch, v)
	if err != nil {
		return nil, err
	}
	text, err := pyjson.CompactSorted(v.Data)
	if err != nil {
		return nil, domain.ErrCallCapture
	}
	sealed, err := siv.Encrypt(nil, key, []byte(text), scope)
	if err != nil {
		return nil, domain.ErrCallCapture
	}
	v.Data = map[string]any{"sealed": base64.URLEncoding.EncodeToString(sealed)}
	return &v, nil
}

func OpenTemporaryPlan(secret, tenant, launch string, v domain.TemporaryPlan) (map[string]any, error) {
	key, scope, err := captureScope(secret, tenant, launch, v)
	if err != nil {
		return nil, err
	}
	wire, ok := v.Data["sealed"].(string)
	if !ok || len(v.Data) != 1 {
		return nil, domain.ErrCallCapture
	}
	sealed, err := base64.URLEncoding.Strict().DecodeString(wire)
	if err != nil {
		return nil, domain.ErrCallCapture
	}
	data, err := siv.Decrypt(key, sealed, scope)
	if err != nil {
		return nil, domain.ErrCallCapture
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var plan map[string]any
	if !json.Valid(data) || d.Decode(&plan) != nil || plan == nil {
		return nil, domain.ErrCallCapture
	}
	return plan, nil
}
