package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// An empty workspace has one deleted local audit record. It must never be
// treated as a live space or sent to the external service as a space ID.
func ActivationAnchor(tenant string) (string, string) {
	key := "dify-kfs-greenfield-activation:" + tenant
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(key)).String(), key
}

const ZeroSpaceWatermark = `{"content_policy_revision":0,"external_access_epoch":0,"membership_epoch":0,"space_acl_epoch":0}`

type CutoverCommand struct {
	LifecycleScope
	Revision int64
	Digest   string
}

type CutoverAck struct {
	Effective, Updated time.Time
	Applied, Replayed  bool
}

type RemoteSpace struct {
	ID, ProvisioningKey string
	Revision            int64
}

func cutoverDigest(body []byte) string {
	h := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(h[:])
}

// Empty-workspace commands use the same canonical IDs on both sides of a
// process restart, even when an acknowledgement was lost in transit.
func EmptyCutover(tenant, operation string, revision int64) (CutoverCommand, error) {
	var result CutoverCommand
	if uuid.Validate(tenant) != nil || revision < 1 || revision > 9007199254740991 {
		return result, ErrProductOperation
	}
	payload := Object{"namespaceId": tenant}
	var watermark []byte
	switch operation {
	case FreezeWorkspace:
		watermark = []byte(ZeroSpaceWatermark)
		payload["freezeRevision"], payload["sourceTaskWatermark"] = revision, 0
	case ActivateWorkspace:
		watermark = []byte(`{"final_revision_watermark":` + ZeroSpaceWatermark + `,"final_task_watermark":0}`)
		payload["activationRevision"] = revision
	default:
		return result, ErrProductOperation
	}
	result.Digest = cutoverDigest(watermark)
	payload["sourceRevisionDigest"] = result.Digest
	raw, err := json.Marshal(payload)
	if err != nil {
		return result, err
	}
	anchor, _ := ActivationAnchor(tenant)
	result.LifecycleScope = LifecycleScope{Tenant: tenant, Control: anchor, Operation: operation, Trace: cutoverDigest(raw)}
	result.Revision = revision
	return result, nil
}

type CutoverReceipt struct {
	Command CutoverCommand
	Ack     CutoverAck
}

func (a CutoverAck) Valid() bool {
	return a.Applied != a.Replayed && !a.Effective.IsZero() && !a.Updated.Before(a.Effective)
}

const EmptyShadowEvidence = `{"basis":"no-local-control-spaces","schema_version":"knowledge-fs-greenfield-traffic-zero/v1"}`

// Python's datetime.isoformat() keeps all six fractional digits when present.
func EmptyShadowDigest(owner string, at time.Time) string {
	at = at.UTC().Truncate(time.Microsecond)
	layout := "2006-01-02T15:04:05"
	if at.Nanosecond() != 0 {
		layout += ".000000"
	}
	body, _ := json.Marshal(Object{"completed_at": at.Format(layout) + "+00:00", "completed_by_account_id": owner,
		"completed_by_operator": "knowledge-fs-cutover", "producer": "dify-shadow-authorizer", "traffic_zero_evidence": json.RawMessage(EmptyShadowEvidence)})
	return cutoverDigest(body)
}
