package adapter

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func myScaleTest(t *testing.T, handler func(string, *http.Request) string) (MyScale, domain.Index) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if !ok || user != "lab" || pw != "secret" || r.URL.Query().Get("mutations_sync") != "2" || r.URL.Query().Get("wait_end_of_query") != "1" {
			t.Error("invalid headers or missing write settings")
		}
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, handler(string(body), r))
	}))
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	port, _ := strconv.Atoi(u.Port())
	return MyScale{Host: u.Hostname(), Port: port, User: "lab", Password: "secret", Database: "knowledge", FTSParams: "tokenizer=chinese"}, domain.Index{Backend: "myscale", Tenant: "tenant", Collection: "OldCollection", Dataset: "one"}
}

func TestMyScaleSearch(t *testing.T) {
	const query = "Dify's workflow"
	v, k := myScaleTest(t, func(sql string, r *http.Request) string {
		for _, part := range []string{"FROM knowledge.oldcollection", "'dataset_id')='one'", "'document_id') IN ('doc')", "LIMIT 3 FORMAT JSON"} {
			if !strings.Contains(sql, part) {
				t.Error(sql)
			}
		}
		if strings.Contains(sql, "TextSearch(") {
			if strings.Contains(sql, query) || r.URL.Query().Get("param_query") != query || !strings.Contains(sql, "TextSearch('enable_nlq=false')(text, {query:String})") || !strings.Contains(sql, "ORDER BY dist DESC") {
				t.Error(sql)
			}
		} else if !strings.Contains(sql, "distance(vector, [1,0])") || !strings.Contains(sql, "AND dist < 0.5 ORDER BY dist ASC") {
			t.Error(sql)
		}
		return `{"rows":1,"data":[{"id":"node","metadata":{"doc_id":"node","document_id":"doc","dataset_id":"one","is_summary":1},"text":"result","dist":0.25}]}`
	})
	for _, q := range []domain.VectorQuery{{Text: query}, {Vector: []float64{1, 0}, Threshold: 0.5}} {
		q.Documents = []string{"doc"}
		q.Limit = 3
		got, err := v.Search(t.Context(), k, q)
		score := .25
		if len(q.Vector) > 0 {
			score = .75
		}
		if err != nil || len(got) != 1 || !got[0].Summary || got[0].Score != score {
			t.Fatal(got, err)
		}
	}
}

func TestMyScaleIncompleteInventory(t *testing.T) {
	const row = `{"id":"a","metadata":{"doc_id":"a","dataset_id":"one","document_id":"doc"}}`
	for _, page := range []string{`{"rows":1,"data":[` + row + `]}`, `{"rows":2,"data":[` + row + `]}`, `{"rows":2,"data":[` + row + "," + row + `]}`, `{"data":[]}`} {
		v, k := myScaleTest(t, func(sql string, _ *http.Request) string {
			if !strings.HasPrefix(sql, "SELECT id,metadata FROM ") {
				t.Error(sql)
			}
			return page
		})
		if v.VerifyAndPrune(t.Context(), k, []string{"absent"}) == nil {
			t.Error(page)
		}
	}
}

func TestMyScaleDDLAndCleanup(t *testing.T) {
	var calls []string
	v, k := myScaleTest(t, func(sql string, _ *http.Request) string {
		calls = append(calls, sql)
		switch {
		case strings.HasPrefix(sql, "SELECT name"):
			return `{"rows":0,"data":[]}`
		case strings.HasPrefix(sql, "SELECT DISTINCT"):
			return `{"rows":1,"data":[{"id":"item","revision":""}]}`
		}
		return ""
	})
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: k.Dataset, Node: "item", Document: "doc"}, Vector: []float64{1, 0}, Content: "Dify's workflow"}
	if err := v.Upsert(t.Context(), k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 6 || !strings.Contains(calls[2], "VECTOR INDEX vidx vector TYPE DEFAULT('metric_type = Cosine')") || !strings.Contains(calls[2], "INDEX text_idx text TYPE fts('tokenizer=chinese')") || !strings.Contains(calls[4], " FORMAT JSONEachRow\n") || !strings.Contains(calls[4], `"text":"Dify's workflow"`) || !strings.HasPrefix(calls[5], "ALTER TABLE knowledge.oldcollection DELETE WHERE ") || !strings.Contains(calls[5], "'dataset_id')='one' AND id IN ('item') AND "+myScaleRevision+"=''") {
		t.Fatal(calls)
	}
}
