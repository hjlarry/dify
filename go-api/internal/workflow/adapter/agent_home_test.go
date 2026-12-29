package adapter

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentHomeSnapshotProtocol(t *testing.T) {
	req := domain.AgentHomeRequest{Tenant: "tenant", Agent: "agent", ID: "snapshot", BindingRef: "retained/sandbox"}
	for _, tc := range []struct {
		name      string
		status    int
		body, ref string
		failure   error
	}{
		{"captured", 200, `{"snapshot_ref":"home/private"}`, "home/private", nil},
		{"unsupported", 200, `{"snapshot_ref":null}`, "", nil},
		{"absent", 200, `{}`, "", domain.ErrAgentUnavailable},
		{"malformed", 200, `{"snapshot_ref":""}`, "", domain.ErrAgentUnavailable},
		{"extra", 200, `{"snapshot_ref":null,"x":null}`, "", domain.ErrAgentUnavailable},
		{"redirect", 307, `{}`, "", domain.ErrAgentUnavailable},
		{"expired", 404, `{}`, "", domain.ErrAgentBinding},
		{"quota", 413, `{"detail":{"message":"quota"}}`, "", &domain.AgentHomeFailure{TooLarge: true, Message: "quota"}},
		{"remote", 500, `{"detail":"capture failed"}`, "", &domain.AgentHomeFailure{Message: "capture failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer secret" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid request")
				}
				switch r.URL.Path {
				case "/internal/home-snapshots/from-binding":
					if len(body) != 4 || body["agent_id"] != req.Agent || body["tenant_id"] != req.Tenant || body["backend_binding_ref"] != req.BindingRef || body["home_snapshot_id"] != req.ID {
						t.Error(body)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				case "/internal/home-snapshots/delete":
					if len(body) != 1 || body["snapshot_ref"] != tc.ref || tc.ref == "" {
						t.Error(body)
					}
					w.WriteHeader(204)
				default:
					t.Error(r.URL.Path)
				}
			}, 0)
			ref, err := client.CheckpointHome(t.Context(), req)
			if ref != tc.ref {
				t.Fatalf("ref=%q err=%v", ref, err)
			}
			if want, ok := tc.failure.(*domain.AgentHomeFailure); ok {
				var got *domain.AgentHomeFailure
				if !errors.As(err, &got) || *got != *want {
					t.Fatalf("reported failure %#v", err)
				}
			} else if !errors.Is(err, tc.failure) {
				t.Fatalf("err=%v want %v", err, tc.failure)
			}
			if ref != "" {
				if err = client.DeleteHome(t.Context(), ref); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
