package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestDurableImport(t *testing.T) {
	for _, tc := range []struct {
		model    string
		input    domain.Object
		kind, id string
	}{
		{"SourceImportPagesPayload", domain.Object{"pages": []any{domain.Object{"workspace_id": "空间", "type": "wiki", "pageId": "😀"}}}, "online-document-import", `["\u7a7a\u95f4","\ud83d\ude00"]`},
		{"SourceImportFilesPayload", domain.Object{"files": []any{domain.Object{"id": "doc", "name": "pdf"}}}, "online-drive-import", `["","doc"]`},
	} {
		data, err := productPayload(tc.model, tc.input)
		if err != nil {
			t.Fatal(err)
		}
		out, err := durableImport(data)
		if err != nil || out["kind"] != tc.kind || out["items"].([]any)[0].(domain.Object)["providerItemId"] != tc.id {
			t.Fatal(out, err)
		}
	}
}

func TestProductWriteValidation(t *testing.T) {
	s, scope, _ := productService(t)
	called := false
	s.ProductJSON = func(context.Context, domain.SpaceGrant, domain.ProductCall) (any, error) {
		called = true
		return nil, nil
	}
	for _, key := range []string{"", "1234567", " spaced key", "bad\nheader", "header-不可", strings.Repeat("a", 256)} {
		_, err := s.WriteProduct(t.Context(), scope, ProductWrite{Operation: "syncSource", Idempotent: true}, "source", nil, domain.ProductCall{Idempotency: key})
		if !errors.Is(err, domain.SpaceRejection(400)) {
			t.Fatal(key, err)
		}
	}
	for _, key := range []string{"12345678", "two parts", strings.Repeat("a", 255)} {
		if err := domain.ProductIdempotency(key); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		model string
		body  domain.Object
	}{
		{"SourceSyncPolicyPayload", domain.Object{"enabled": true, "mode": "custom", "expectedRevision": 0, "expectedSourceVersion": 2}},
		{"CrawlImportPayload", domain.Object{"sourceUrls": []any{"url"}, "pages": []any{domain.Object{"sourceUrl": "different", "content": ""}}}},
		{"CrawlImportPayload", domain.Object{"sourceUrls": []any{" "}}},
		{"CrawlImportPayload", domain.Object{"sourceUrls": []any{"url"}, "sourceUpdate": domain.Object{"expectedVersion": 3}}},
	} {
		if _, err := productPayload(tc.model, tc.body); err == nil {
			t.Fatal(tc)
		}
	}
	if called {
		t.Fatal("invalid request reached remote")
	}
}
func TestSpaceDocumentCommands(t *testing.T) {
	for _, pair := range []struct {
		model    string
		revision int
		ok       bool
	}{
		{"BulkLogicalDocumentDeletePayload", 0, true}, {"BulkDocumentDeletePayload", 0, false}, {"BulkLogicalDocumentDeletePayload", -1, false}, {"BulkDocumentDeletePayload", 1, true},
	} {
		raw := domain.Object{"documents": []any{domain.Object{"document_id": "doc", "expectedRevision": pair.revision}}}
		body, err := productPayload(pair.model, raw)
		if (err == nil) != pair.ok {
			t.Fatalf("%s: %v %v", pair.model, body, err)
		}
		if pair.ok && body["documents"].([]any)[0].(domain.Object)["documentId"] != "doc" {
			t.Fatal(body)
		}
	}
	for _, tc := range []struct {
		ids   []any
		valid bool
	}{{[]any{" a ", "b"}, true}, {[]any{"a", " a"}, false}, {[]any{" "}, false}, {[]any{}, false}} {
		body, err := productPayload("DocumentBatchDownloadPayload", domain.Object{"document_ids": tc.ids})
		if (err == nil) != tc.valid || tc.valid && body["document_ids"].([]any)[0] != "a" {
			t.Fatal(tc, body, err)
		}
	}
	for _, raw := range []string{"   ", "  ab "} {
		q, err := ProductQuery("LogicalDocumentListQuery", domain.Object{"query": raw})
		if err != nil || q["query"] != strings.TrimSpace(raw) || q["limit"] != "50" || len(q) == 2 && q["query"] == "" {
			t.Fatal(q, err)
		}
	}
}
func TestSpaceDocumentRevisionNumbers(t *testing.T) {
	for raw, want := range map[string]string{"2.0": "2", "1e2": "100", "2.2": "", "-0": "0", "9007199254740993": "9007199254740993"} {
		row, err := productPayload("LogicalDocumentDeletePayload", domain.Object{"expected_revision": json.Number(raw)})
		if want == "" {
			if err == nil {
				t.Fatal(raw, row)
			}
		} else if err != nil || row["expectedRevision"] != json.Number(want) {
			t.Fatal(raw, row, err)
		}
	}
}
func TestSpaceReindexTarget(t *testing.T) {
	for _, all := range []any{nil, false, true} {
		for _, ids := range []any{nil, []any{}, []any{"doc"}} {
			in := domain.Object{"all": all, "documentIds": ids}
			_, err := productPayload("DocumentReindexPayload", in)
			values, _ := ids.([]any)
			want := all == true && ids == nil || all != true && len(values) > 0
			if (err == nil) != want {
				t.Fatal(in, err)
			}
		}
	}
	result := domain.Object{"items": []any{domain.Object{"documentId": "doc", "status": "conflict"}}, "total": 1}
	if _, err := productResponse("KnowledgeFSBulkDocumentAvailabilityResponse", result); err != nil {
		t.Fatal(err)
	}
	result["items"].([]any)[0].(domain.Object)["status"] = "ready"
	if _, err := productResponse("KnowledgeFSBulkDocumentAvailabilityResponse", result); err == nil {
		t.Fatal("incomplete success accepted")
	}
}
