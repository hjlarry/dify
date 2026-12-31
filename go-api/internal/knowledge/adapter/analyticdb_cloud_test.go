package adapter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func analyticCloudTest() (AnalyticCloud, domain.Index) {
	return AnalyticCloud{Region: "cn-hangzhou", Instance: "gp-local", Namespace: "dify", Account: "test", KeyID: "local", KeySecret: "local-only", Password: "test-only", NamespacePassword: "local-ns"}, domain.Index{Backend: "analyticdb", Tenant: "test", Dataset: "own", Collection: "LegacyCollection"}
}

// The SDK supplies lowercase keys before net/http serializes the request.
func analyticHeaders(raw http.Header) http.Header {
	headers := make(http.Header)
	for name, values := range raw {
		headers[http.CanonicalHeaderKey(name)] = values
	}
	return headers
}

func TestAnalyticCloudQuery(t *testing.T) {
	v, k := analyticCloudTest()
	ctx := t.Context()
	q := domain.VectorQuery{Vector: []float64{1, 0}, Documents: []string{"doc"}, Limit: 3, Threshold: .7}
	called := false
	v.Transport = sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
		called = true
		r.Header = analyticHeaders(r.Header)
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.URL.Scheme != "https" || r.URL.Hostname() != "gpdb.aliyuncs.com" || r.Header.Get("Authorization") == "" || r.Header.Get("X-Acs-Action") != "QueryCollectionData" || r.Form.Get("Collection") != "legacycollection" || r.Form.Get("TopK") != "3" || r.Form.Get("Vector") != "[1,0]" || r.PostForm.Get("Filter") != "metadata_->>'dataset_id' = 'own' AND metadata_->>'document_id' IN ('doc')" {
			t.Fatalf("unexpected request %s %s %s, vector=%q, filter=%q", r.Method, r.URL.Hostname(), r.Header.Get("X-Acs-Action"), r.Form.Get("Vector"), r.PostForm.Get("Filter"))
		}
		const data = `{"Status":"success","Matches":{"match":[
   {"Id":"first","Metadata":{"ref_doc_id":"n1","page_content":"old","metadata_":"{\"doc_id\":\"n1\",\"dataset_id\":\"own\",\"document_id\":\"doc\"}"},"Score":0.51},
   {"Id":"second","Metadata":{"ref_doc_id":"n2","page_content":"new","metadata_":"{\"doc_id\":\"n2\",\"dataset_id\":\"own\",\"document_id\":\"doc\"}"},"Score":0.96},
   {"Id":"third","Metadata":{"ref_doc_id":"n3","page_content":"other","metadata_":"{\"doc_id\":\"n3\",\"dataset_id\":\"other\",\"document_id\":\"doc\"}"},"Score":1}
  ]}}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	got, err := v.Search(ctx, k, q)
	if !called || err != nil || len(got) != 1 || got[0].Node != "n2" || got[0].Score != .96 {
		t.Fatal(called, got, err)
	}
	called = false
	q.Documents = []string{"invalid'"}
	if _, err := v.Search(ctx, k, q); err != domain.ErrVectorRoute || called {
		t.Fatal(called, err)
	}
}

func TestAnalyticCloudCancellation(t *testing.T) {
	v, k := analyticCloudTest()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v.Transport = sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(time.Second):
			t.Error("SDK lost cancellation")
			return nil, context.DeadlineExceeded
		}
	})
	if err := v.Delete(ctx, k, []string{"doc"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v.Transport = sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("injected " + v.NamespacePassword)
	})
	if err := v.Delete(t.Context(), k, []string{"doc"}); err != domain.ErrVectorStore {
		t.Fatal("unredacted error")
	}
}

func TestAnalyticCloudRejectsIncompletePages(t *testing.T) {
	const row = `{"Id":"id-a","Metadata":{"ref_doc_id":"a","page_content":"text","metadata_":"{\"doc_id\":\"a\",\"dataset_id\":\"own\",\"document_id\":\"doc\"}"}}`
	for _, tc := range []struct{ first, next string }{
		{`{"Status":"fail","Matches":{"match":[]}}`, ""},
		{`{"Status":"success","Total":2,"Matches":{"match":[` + row + `]}}`, `{"Status":"success","Total":2,"Matches":{"match":[]}}`},
		{`{"Status":"success","Total":2,"Matches":{"match":[` + row + `]}}`, `{"Status":"success","Total":2,"Matches":{"match":[` + row + `]}}`},
		{`{"Status":"success","Total":2,"Matches":{"match":[` + row + `]}}`, `{"Status":"success","Total":1,"Matches":{"match":[]}}`},
	} {
		v, k := analyticCloudTest()
		pages := 0
		v.Transport = sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
			if analyticHeaders(r.Header).Get("X-Acs-Action") != "QueryCollectionData" {
				t.Fatal("delete attempted")
			}
			data := tc.first
			if pages == 1 {
				data = tc.next
			}
			if data == "" || pages > 1 {
				t.Fatal("unexpected extra page")
			}
			pages++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
		})
		if err := v.VerifyAndPrune(t.Context(), k, nil); err != domain.ErrVectorStore {
			t.Fatal(err)
		}
		if pages == 0 || pages == 1 && tc.next != "" {
			t.Fatal(pages)
		}
	}
}
