package adapter_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestKnowledgeFSProtocol(t *testing.T) {
	var invoked, leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer other.Close()
	const doc = `{"mode":"deep","metrics":{"totalMs":3.1,"degradationFlags":["dense"]},"answerTraceId":"answer","traceId":"trace","items":[{"nodeId":"one","citation":{"artifactHash":"sha","documentAssetId":"doc","documentVersion":2,"sectionPath":["a","b"],"pageNumber":0},"projectionIds":["p"],"score":1.14,"sources":["pageindex"],"text":"evidence"}]}`
	owner := domain.Caller{Tenant: "t", User: "user", App: "app", Role: "account"}
	q := domain.SpaceQuery{Caller: owner, ControlSpace: "control", QueryID: uuid.NewString(), Query: "question", Images: []domain.QueryImage{{Upload: "file", Grant: "image-authorization"}}, Filters: domain.Object{"tags": []string{"manual"}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		invoked.Add(1)
		if r.Method != "POST" || r.URL.Path != "/api/knowledge-spaces/physical/retrieval-tests" || r.Header.Get("Authorization") != "Bearer capability" || r.Header.Get("X-Trace-Id") != "request" || r.Header.Get("X-KnowledgeFS-Error-Contract") != "2" {
			t.Error("invalid knowledge operation")
		}
		data, _ := io.ReadAll(r.Body)
		grant, _ := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Knowledge-FS-Query-Image-Grants"))
		var payload domain.Object
		if string(grant) != `{"g":["image-authorization"],"v":1}` || json.Unmarshal(data, &payload) != nil || payload["includeText"] != true || payload["queryId"] != q.QueryID || payload["filters"] == nil || !strings.Contains(string(data), `"queryImages":[{"uploadFileId":"file"}]`) || strings.Contains(string(data), "authorization") || strings.Contains(string(data), "capability") {
			t.Error("authorization in wrong channel")
		}
		switch payload["query"] {
		case "redirect":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "large":
			_, _ = io.WriteString(w, strings.Repeat(" ", 1025))
		case "bad":
			_, _ = io.WriteString(w, strings.Replace(doc, `"score":1.14`, `"score":null`, 1))
		case "invalid":
			w.WriteHeader(403)
			_, _ = io.WriteString(w, "private error")
		default:
			_, _ = io.WriteString(w, doc)
		}
	}))
	defer server.Close()
	issue := func(ctx context.Context, caller domain.Caller, id string) (domain.RetrievalCapability, error) {
		if id != "control" {
			return domain.RetrievalCapability{}, errors.New("no binding")
		}
		return domain.RetrievalCapability{Tenant: owner.Tenant, App: owner.App, ControlSpace: id, Space: "physical", Token: "capability", Trace: "request"}, nil
	}
	client, err := adapter.NewSpaceClient(server.URL+"/api/", 2*time.Second, 1024, issue)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	r, err := client.Retrieve(t.Context(), q)
	if err != nil || len(r.Items) != 1 || r.Items[0].Citation["document_asset_id"] != "doc" || r.Items[0].Score != 1.14 || r.Trace != "trace" || r.AnswerTrace != "answer" || r.Metrics.TotalMS != 3.1 || len(r.Metrics.Flags) != 1 {
		t.Fatal(r, err)
	}
	for _, query := range []string{"redirect", "bad", "large", "invalid"} {
		req := q
		req.Query = query
		if _, err = client.Retrieve(t.Context(), req); err != domain.ErrRetrieval {
			t.Fatal(query, err)
		}
	}
	foreignApp, foreignTenant, duplicate, unbound := q, q, q, q
	foreignApp.Caller.App = "other"
	foreignTenant.Caller.Tenant = "other"
	duplicate.Images = []domain.QueryImage{q.Images[0], q.Images[0]}
	unbound.ControlSpace = "missing"
	for _, req := range []domain.SpaceQuery{foreignApp, foreignTenant, duplicate, unbound} {
		if _, err = client.Retrieve(t.Context(), req); err == nil {
			t.Fatal("accepted invalid query or scope")
		}
	}
	if invoked.Load() != 5 || leaked.Load() != 0 {
		t.Fatal(invoked.Load(), leaked.Load())
	}
}
