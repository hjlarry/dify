package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type commandTest struct {
	LifecycleStore
	cmd                         *domain.LifecycleCommand
	result                      domain.LifecycleResult
	remote                      domain.RemoteSpace
	recovered, deleted, revoked bool
	revokeError                 error
}

func (*commandTest) SpaceRepairs(context.Context, int) ([]domain.SpaceRepair, error) { return nil, nil }
func (f *commandTest) ClaimLifecycle(context.Context, bool, int) (*domain.LifecycleCommand, error) {
	c := f.cmd
	f.cmd = nil
	return c, nil
}
func (f *commandTest) SettleLifecycle(_ context.Context, _ domain.LifecycleCommand, r domain.LifecycleResult) error {
	f.result = r
	return nil
}
func (f *commandTest) RecoverDeletion(_ context.Context, c domain.LifecycleCommand, r domain.RemoteSpace) error {
	if r != f.remote || c.Target.Remote != "" {
		return errors.New("unexpected recovery")
	}
	f.recovered = true
	return nil
}
func (f *commandTest) List(context.Context, string, string) ([]domain.RemoteSpace, error) {
	return []domain.RemoteSpace{{ProvisioningKey: "unrelated"}, f.remote}, nil
}
func (f *commandTest) Provision(context.Context, domain.ProvisionRequest) (domain.RemoteSpace, error) {
	return domain.RemoteSpace{}, errors.New("unexpected provision")
}
func (f *commandTest) Delete(_ context.Context, d domain.DeletionRequest) (domain.DeletionProgress, error) {
	if !f.recovered || f.remote.ID != d.Remote || d.Revision != f.remote.Revision {
		return domain.DeletionProgress{}, errors.New("unrecovered identity")
	}
	f.deleted = true
	return domain.DeletionProgress{Phase: "completed", Revision: 7}, nil
}
func (f *commandTest) Revoke(context.Context, domain.RevokeRequest) (domain.RevokeAck, error) {
	f.revoked = true
	return domain.RevokeAck{}, f.revokeError
}

func TestLifecycleRecovery(t *testing.T) {
	for _, test := range []string{"missing", "disabled", "never_sent", "recovered", "invalid", "expired", "wrong_key", "unrecognized", "deleted", "terminal", "unconfirmed", "mismatched", "network"} {
		t.Run(test, func(t *testing.T) {
			op := uuid.NewString()
			c := &domain.LifecycleCommand{LifecycleBinding: domain.LifecycleBinding{OperationID: op, IdempotencyKey: "local"}, Operation: "delete", Schema: 1, Attempt: 31, Expires: time.Now().Add(time.Minute),
				Target: domain.LifecycleTarget{State: "deleting", OperationID: op, ProvisioningKey: "dify:t:key"}}
			f := &commandTest{cmd: c, remote: domain.RemoteSpace{ID: uuid.NewString(), Revision: 6}}
			w := SpaceLifecycle{Store: f, Remote: f, Enabled: true, Batch: 25, LeaseSeconds: 60}
			p := domain.Object{"schema_version": 1, "expected_revision": 0, "idempotency_key": "local", "provisioning_key": "dify:t:key"}
			expected := ""
			switch test {
			case "missing":
				expected = "KNOWLEDGE_FS_SPACE_NOT_FOUND"
			case "never_sent", "disabled":
				w.Enabled = false
				c.Target.Unattempted = test == "never_sent"
			case "recovered":
				f.remote.ProvisioningKey = c.Target.ProvisioningKey
			case "invalid":
				p["expected_revision"] = nil
				expected = "KNOWLEDGE_FS_REQUEST_INVALID"
			case "expired":
				c.Schema = 2
				expected = "KNOWLEDGE_FS_REQUEST_INVALID"
			case "wrong_key":
				p["idempotency_key"] = "other"
				expected = "KNOWLEDGE_FS_REQUEST_INVALID"
			case "unrecognized":
				c.Operation = "repair"
				expected = "UNSUPPORTED_OPERATION"
			default:
				c.Operation = "revoke"
				c.Target.Remote = f.remote.ID
				c.Target.OperationID = uuid.NewString()
				c.Target.DeleteStatus = "processing"
				p["knowledge_space_id"] = c.Target.Remote
				p["grant_id"] = uuid.NewString()
				p["event_id"] = op
				p["reason_code"] = "permission_revoked"
				p["revoke_sequence"] = 3
				f.revokeError = domain.ErrRemoteSpaceDeleted
				switch test {
				case "deleted":
					c.Target.State = "deleted"
					c.Target.DeleteStatus = "succeeded"
				case "unconfirmed":
					c.Target.DeleteStatus = ""
					expected = "KNOWLEDGE_FS_REQUEST_FAILED"
				case "mismatched":
					p["knowledge_space_id"] = uuid.NewString()
					expected = "KNOWLEDGE_FS_REQUEST_INVALID"
				case "network":
					f.revokeError = errors.New("private response")
					expected = "KNOWLEDGE_FS_REQUEST_FAILED"
				}
			}
			c.Payload, _ = json.Marshal(p)
			if err := w.RunBatch(t.Context()); err != nil {
				t.Fatal(err)
			}
			r := f.result
			if c.RetrySeconds() != 256 || r.Code != expected || strings.Contains(r.Message, "private") || r.CancelProvision != (!w.Enabled) || r.RemoteAbsent != (test == "disabled") || r.RemoteDeleted != (test == "terminal") || f.deleted != (test == "recovered") || f.revoked != (test == "terminal" || test == "network" || test == "unconfirmed") {
				t.Fatal(r, f)
			}
		})
	}
}
