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
	for _, tc := range []string{"ok", "loop", "other", "invalid", "oversize", "redirect"} {
		t.Run(tc, func(t *testing.T) {
			var n atomic.Int32
			client := lifecycleClient(t, func(w http.ResponseWriter, r *http.Request) {
				i := n.Add(1)
				if r.Method != "GET" || r.URL.Path != "/prefix/knowledge-spaces" || r.URL.Query().Get("limit") != "100" || r.Header.Get("Authorization") != "Bearer worker-"+r.Header.Get("X-Trace-Id") || i > 1 && r.URL.Query().Get("cursor") != "next+" {
					t.Error("invalid list")
				}
				w.Header().Set("Content-Type", "application/json")
				if i == 1 || tc == "loop" {
					io.WriteString(w, `{"items":[],"nextCursor":"next+"}`)
					return
				}
				switch tc {
				case "other":
					fmt.Fprintf(w, `{"items":[{"tenantId":"other","id":%q,"slug":"one","revision":1}]}`, remote)
				case "invalid":
					io.WriteString(w, `{"items":[],"internal":1}`)
				case "oversize":
					io.WriteString(w, strings.Repeat(" ", 1<<20)+`{"items":[]}`)
				case "redirect":
					http.Redirect(w, r, "/unexpected", 302)
				default:
					fmt.Fprintf(w, `{"items":[{"tenantId":%q,"id":%q,"slug":"one","revision":1,"extra":"opaque"}]}`, tenant, remote)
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
		cmd, err := domain.EmptyCutover(tenant, op, 11)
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
						if reply["sourceTaskWatermark"] != float64(0) {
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
