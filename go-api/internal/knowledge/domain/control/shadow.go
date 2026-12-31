package control

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const (
	ShadowProducer = "dify-shadow-authorizer"
	ShadowOperator = "knowledge-fs-cutover"
)

func (w Watermark) Covers(other Watermark) bool {
	return w.Membership >= other.Membership && w.SpaceACL >= other.SpaceACL && w.External >= other.External && w.Policy >= other.Policy
}

type ShadowAuthorizationObservationInput struct {
	Schema     string    `json:"schema_version"`
	Tenant     string    `json:"tenant_id"`
	Key        string    `json:"diff_key"`
	Control    *string   `json:"control_space_id"`
	Principal  string    `json:"principal"`
	Legacy     *bool     `json:"legacy_allowed"`
	Allowed    bool      `json:"dify_allowed"`
	Reason     string    `json:"reason"`
	Revision   Watermark `json:"observed_revision"`
	ObservedAt string    `json:"observed_at"`
	Producer   string    `json:"producer"`
}

func (in ShadowAuthorizationObservationInput) Check(tenant string, start time.Time, required Watermark) (time.Time, error) {
	stamp, err := time.Parse(time.RFC3339Nano, in.ObservedAt)
	if err != nil || stamp.Before(start) || stamp.After(time.Now()) {
		return time.Time{}, errors.New("invalid shadow observation time")
	}
	if in.Tenant != tenant || in.Producer != ShadowProducer {
		return time.Time{}, errors.New("unexpected shadow producer or workspace")
	}
	if !in.Revision.Covers(required) {
		return time.Time{}, errors.New("shadow observation revision is stale")
	}
	return stamp, nil
}

func (in ShadowAuthorizationObservationInput) Decision() string {
	switch {
	case in.Legacy == nil:
		return "unknown"
	case *in.Legacy == in.Allowed:
		return "match"
	case in.Allowed:
		return "expanded"
	default:
		return "tightened"
	}
}

func (in ShadowAuthorizationObservationInput) CanReplace(decision string, prior Watermark) bool {
	return (decision == "unknown" || decision == "expanded") && (in.Decision() == "match" || in.Decision() == "tightened") && in.Revision.Covers(prior)
}

func evidenceHash(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func EvidenceDigest(item any) (string, error) {
	raw, err := pyjson.CompactASCII(item)
	if err != nil {
		return "", err
	}
	return evidenceHash(raw), nil
}
