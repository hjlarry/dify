package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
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
	Revision  int64
	Watermark control.Watermark
	Tasks     int64
	Digest    string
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
	anchor, _ := ActivationAnchor(tenant)
	return WorkspaceCutover(tenant, anchor, operation, revision, control.Watermark{}, 0)
}

func WorkspaceCutover(tenant, anchor, operation string, revision int64, mark control.Watermark, tasks int64) (CutoverCommand, error) {
	var result CutoverCommand
	const maxSafe = 9007199254740991
	if uuid.Validate(tenant) != nil || uuid.Validate(anchor) != nil || revision < 1 || revision > maxSafe || tasks < 0 || !mark.Covers(control.Watermark{}) {
		return result, ErrProductOperation
	}
	payload := Object{"namespaceId": tenant}
	var evidence any = mark
	switch operation {
	case FreezeWorkspace:
		if tasks > maxSafe {
			return result, ErrProductOperation
		}
		payload["freezeRevision"], payload["sourceTaskWatermark"] = revision, tasks
	case ActivateWorkspace:
		evidence = Object{"final_revision_watermark": mark, "final_task_watermark": tasks}
		payload["activationRevision"] = revision
	default:
		return result, ErrProductOperation
	}
	digest, err := control.EvidenceDigest(evidence)
	if err != nil {
		return result, err
	}
	payload["sourceRevisionDigest"] = digest
	raw, err := json.Marshal(payload)
	if err != nil {
		return result, err
	}
	result.LifecycleScope = LifecycleScope{Tenant: tenant, Control: anchor, Operation: operation, Trace: cutoverDigest(raw)}
	result.Revision, result.Watermark, result.Tasks, result.Digest = revision, mark, tasks, digest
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

type CutoverRequest struct {
	Tenant, Operation string
	Version           int64
	At, Cutoff        time.Time
}
