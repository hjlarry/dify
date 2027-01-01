package adapter

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func TestExternalCardProfile(t *testing.T) {
	for _, input := range []string{`{"a":1,"a":2}`, `{"inner":{"b":1,"b":2}}`, `{"n":1e999}`, `{}{}`} {
		if _, err := strictObject([]byte(input)); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	for _, u := range []string{"http://example.org", "https://user@example.org", "https://example.org/?key=x", "https://example.org/#ignored", "https://example.org:65536"} {
		if _, err := externalEndpoint(u); err == nil {
			t.Fatal(u)
		}
	}
	if checkedInterface("https://example.org", "https://EXAMPLE.org:443/a2a") != nil || checkedInterface("https://example.org", "https://another.example.org/a2a") == nil {
		t.Fatal("origin policy")
	}
	const template = `{"name":"read","version":"1","description":"ok","supportedInterfaces":[{"url":"%s","protocolVersion":"1.0","protocolBinding":"HTTP+JSON"}],"capabilities":{},"skills":[],"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"]}`
	for _, test := range []struct{ from, to, want string }{
		{"HTTP+JSON", "GRPC", "unsupported_transport"},
		{"1.0", "0.3", "unsupported_protocol_version"},
		{`"capabilities":{}`, `"capabilities":{"extensions":[{"uri":"https://other.invalid","required":true}]}`, "unsupported_required_extension"},
		{`"skills":[]`, `"skills":[{"name":"x","description":"d","tags":[]}]`, "agent_card_field_invalid"},
		{"%s", "https://other.invalid", "invalid_a2a_endpoint"},
		{"ok", "ok", ""},
	} {
		t.Run(test.want, func(t *testing.T) {
			peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != externalCardPath {
					t.Error("unexpected discovery")
				}
				w.Header().Set("Content-Type", "application/a2a+json")
				card := strings.ReplaceAll(template, test.from, test.to)
				fmt.Fprint(w, strings.ReplaceAll(card, "%s", "https://"+r.Host+"/rpc"))
			}))
			defer peer.Close()
			g := ExternalGateway{Client: peer.Client()}
			_, err := g.Verify(t.Context(), domain.ExternalVerify{Endpoint: peer.URL + "/rpc"}, "")
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			failure, ok := err.(*domain.ExternalVerificationError)
			if !ok || failure.Subreason != test.want {
				t.Fatalf("unexpected rejection %+v", err)
			}
		})
	}
}
