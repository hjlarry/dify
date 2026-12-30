package usecase

import (
	"context"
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
