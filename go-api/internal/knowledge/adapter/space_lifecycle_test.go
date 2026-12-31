package adapter_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
)

func lifecycleClient(t *testing.T, h http.HandlerFunc) *adapter.LifecycleClient {
	c, _ := knowledgeReader(t, h, time.Second)
	return &adapter.LifecycleClient{Client: c, Timeout: time.Second, Issue: func(ctx context.Context, s domain.LifecycleScope) (string, error) {
		if s.Action() == "" {
			return "", domain.ErrSpaceDenied
		}
		return "worker-" + s.Trace, nil
	}}
}

func TestSpaceLifecycleList(t *testing.T) {
	tenant, anchor, remote := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, tc := range []string{"ok", "loop", "other", "invalid", "oversize", "redirect", "duplicate_id", "duplicate_key"} {
		t.Run(tc, func(t *testing.T) {
			var n atomic.Int32
			client := lifecycleClient(t, func(w http.ResponseWriter, r *http.Request) {
				i := n.Add(1)
				if r.Method != "GET" || r.URL.Path != "/prefix/knowledge-spaces" || r.URL.Query().Get("limit") != "100" || r.Header.Get("Authorization") != "Bearer worker-"+r.Header.Get("X-Trace-Id") || i > 1 && r.URL.Query().Get("cursor") != "next+" {
					t.Error("invalid list")
				}
				w.Header().Set("Content-Type", "application/json")
				if i == 1 || tc == "loop" {
					_, _ = io.WriteString(w, `{"items":[],"nextCursor":"next+"}`)
					return
				}
				switch tc {
				case "duplicate_id", "duplicate_key":
					id, slug := remote, "two"
					if tc == "duplicate_key" {
						id, slug = uuid.NewString(), "one"
					}
					_, _ = fmt.Fprintf(w, `{"items":[{"tenantId":%q,"id":%q,"slug":"one","revision":1},{"tenantId":%q,"id":%q,"slug":%q,"revision":1}]}`, tenant, remote, tenant, id, slug)
				case "other":
					_, _ = fmt.Fprintf(w, `{"items":[{"tenantId":"other","id":%q,"slug":"one","revision":1}]}`, remote)
				case "invalid":
					_, _ = io.WriteString(w, `{"items":[],"internal":1}`)
				case "oversize":
					_, _ = io.WriteString(w, strings.Repeat(" ", 1<<20)+`{"items":[]}`)
				case "redirect":
					http.Redirect(w, r, "/unexpected", http.StatusFound)
				default:
					_, _ = fmt.Fprintf(w, `{"items":[{"tenantId":%q,"id":%q,"slug":"one","revision":1,"extra":"opaque"}]}`, tenant, remote)
				}
			})
			spaces, err := client.List(t.Context(), tenant, anchor)
			if n.Load() != 2 || (err == nil) != (tc == "ok") {
				t.Fatal(n.Load(), err)
			}
			if tc == "ok" && (len(spaces) != 1 || spaces[0].ID != remote || spaces[0].ProvisioningKey != "dify:"+tenant+":one") {
				t.Fatal(spaces)
			}
		})
	}
}

func TestSpaceLifecycleAcknowledgements(t *testing.T) {
	tenant := uuid.NewString()
	for _, op := range []string{domain.FreezeWorkspace, domain.ActivateWorkspace} {
		cmd, err := domain.WorkspaceCutover(tenant, uuid.NewString(), op, 11, control.Watermark{Membership: 47, SpaceACL: 15}, 39)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []string{"apply", "replay", "tenant", "id", "revision", "digest", "watermark", "both", "clock", "missing", "extra"} {
			t.Run(op+"/"+tc, func(t *testing.T) {
				client := lifecycleClient(t, func(w http.ResponseWriter, r *http.Request) {
					var reply domain.Object
					if r.Method != "POST" || r.Header.Get("X-Trace-Id") != cmd.Trace || json.NewDecoder(r.Body).Decode(&reply) != nil {
						t.Error("bad transition")
						return
					}
					suffix, prefix, stamp, flag := "activate", "activation", "activatedAt", "active"
					if op == domain.FreezeWorkspace {
						suffix, prefix, stamp, flag = "freeze", "freeze", "frozenAt", "frozen"
						if reply["sourceTaskWatermark"] != float64(39) {
							t.Error(reply)
						}
					}
					if r.URL.Path != "/prefix/internal/dify-integration/"+suffix || reply[prefix+"Id"] != cmd.Trace || reply[prefix+"Revision"] != float64(cmd.Revision) || reply["sourceRevisionDigest"] != cmd.Digest {
						t.Error(reply)
					}
					const ts = "2026-12-01T11:00:04.518Z"
					reply["namespaceId"], reply[stamp], reply["updatedAt"] = tenant, ts, ts
					reply[flag], reply["applied"], reply["replayed"] = true, true, false
					switch tc {
					case "replay":
						reply["applied"], reply["replayed"] = false, true
					case "tenant":
						reply["namespaceId"] = uuid.NewString()
					case "id":
						reply[prefix+"Id"] = "other"
					case "revision":
						reply[prefix+"Revision"] = 10
					case "digest":
						reply["sourceRevisionDigest"] = "other"
					case "watermark":
						reply["sourceTaskWatermark"] = 1
					case "both":
						reply["replayed"] = true
					case "clock":
						reply[stamp] = "2026-12-01T11:00:04"
					case "missing":
						delete(reply, "replayed")
					case "extra":
						reply["extra"] = 1
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(reply)
				})
				ack, err := client.Cutover(t.Context(), cmd)
				if (err == nil) != (tc == "apply" || tc == "replay") || ack.Applied != (tc == "apply") || ack.Replayed != (tc == "replay") {
					t.Fatal(ack, err)
				}
			})
		}
	}
}

func TestSpaceLifecycleCommands(t *testing.T) {
	b := domain.LifecycleBinding{Tenant: uuid.NewString(), Control: uuid.NewString(), OperationID: uuid.NewString(), IdempotencyKey: "local-command"}
	remote, grant, event := uuid.NewString(), uuid.NewString(), b.OperationID
	pkey := "dify:" + b.Tenant + ":reports"
	var calls atomic.Int32
	client := lifecycleClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body domain.Object
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer worker-"+b.OperationID || r.Header.Get("X-Trace-Id") != b.OperationID || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/prefix/internal/knowledge-spaces/provision":
			if len(body) != 6 || body["slug"] != "reports" || body["idempotencyKey"] != pkey || body["iconRef"] != "📂" || body["retrievalProfile"] == nil || body["embeddingProfile"] == nil {
				t.Error(body)
			}
			w.WriteHeader(201)
			_, _ = fmt.Fprintf(w, `{"id":%q,"tenantId":%q,"slug":"reports","revision":3}`, remote, b.Tenant)
		case "/prefix/internal/knowledge-spaces/" + remote + "/delete":
			if len(body) != 5 || body["expectedRevision"] != float64(3) || body["controlSpaceId"] != b.Control || body["idempotencyKey"] != b.IdempotencyKey || body["provisioningKey"] != pkey || body["operationId"] != b.OperationID {
				t.Error(body)
			}
			w.WriteHeader(202)
			_, _ = io.WriteString(w, `{"phase":"irreversible","revision":4,"irreversibleAt":"2026-12-31T08:00:00+08:00"}`)
		case "/prefix/internal/capability-grants/" + grant + "/revoke":
			if len(body) != 4 || body["eventId"] != event || body["revokeSequence"] != float64(9) || body["knowledgeSpaceId"] != remote || body["reasonCode"] != "policy" {
				t.Error(body)
			}
			_, _ = io.WriteString(w, `{"highestRevokeSequence":12,"applied":false,"state":"revoked"}`)
		default:
			t.Error(r.URL)
		}
	})
	icon := "📂"
	p := domain.ProvisionRequest{LifecycleBinding: b, Name: "Reports", Slug: "reports", ProvisioningKey: pkey, Icon: &icon, Model: domain.Object{"model": "embedding"}, Profile: domain.Object{"topK": 10}}
	if got, err := client.Provision(t.Context(), p); err != nil || got.ID != remote || got.Revision != 3 || got.ProvisioningKey != pkey {
		t.Fatal(got, err)
	}
	d := domain.DeletionRequest{LifecycleBinding: b, Remote: remote, Revision: 3, ProvisioningKey: pkey}
	if got, err := client.Delete(t.Context(), d); err != nil || got.Phase != "irreversible" || got.Revision != 4 || got.IrreversibleAt.Format(time.RFC3339) != "2026-12-31T00:00:00Z" {
		t.Fatal(got, err)
	}
	revoke := domain.RevokeRequest{LifecycleBinding: b, Remote: remote, Grant: grant, Event: event, Reason: "policy", Sequence: 9}
	if got, err := client.Revoke(t.Context(), revoke); err != nil || got.Applied || got.Sequence != 12 || got.State != "revoked" {
		t.Fatal(got, err)
	}
	revoke.Grant = "../bad"
	if _, err := client.Revoke(t.Context(), revoke); err == nil || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
}

func TestSpaceLifecycleRejections(t *testing.T) {
	b := domain.LifecycleBinding{Tenant: uuid.NewString(), Control: uuid.NewString(), OperationID: uuid.NewString(), IdempotencyKey: "cmd"}
	remote := uuid.NewString()
	for _, bad := range []string{
		`{"phase":"deleted","revision":1}`,
		`{"phase":"accepted","revision":0}`,
		`{"phase":"completed","revision":1,"unexpected":true}`,
		`{"phase":"irreversible","revision":2,"irreversibleAt":"2026-01-01T00:00:00"}`,
		`{"phase":"irreversible","revision":2,"irreversibleAt":null,"irreversible_at":null}`,
		`{"state":"revoked","highestRevokeSequence":-1,"applied":true}`,
		`{"state":"deleted","highestRevokeSequence":1,"applied":true}`,
		`{"state":"active","highestRevokeSequence":2}`,
		`{"state":"revoked","highestRevokeSequence":2,"applied":true,"secret":"private"}`,
		`{"code":"CAPABILITY_SPACE_DELETED"}`,
		`{"code":"CAPABILITY_REVOKE_CONFLICT"}`,
	} {
		t.Run(bad, func(t *testing.T) {
			client := lifecycleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(bad, "CAPABILITY_") {
					w.WriteHeader(409)
				}
				_, _ = io.WriteString(w, bad)
			})
			if _, err := client.Delete(t.Context(), domain.DeletionRequest{LifecycleBinding: b, Remote: remote, Revision: 1, ProvisioningKey: "k"}); err == nil || err == domain.ErrRemoteSpaceDeleted {
				t.Fatal(err)
			}
			_, err := client.Revoke(t.Context(), domain.RevokeRequest{LifecycleBinding: b, Remote: remote, Grant: uuid.NewString(), Event: b.OperationID, Reason: "policy", Sequence: 1})
			if err == nil || (err == domain.ErrRemoteSpaceDeleted) != strings.Contains(bad, "CAPABILITY_SPACE_DELETED") {
				t.Fatal(err)
			}
		})
	}
}
