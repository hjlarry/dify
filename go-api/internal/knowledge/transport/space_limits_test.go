package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestSpaceImageMultipartLimits(t *testing.T) {
	const field = "--b\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\n"
	const file = "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"x.png\"\r\n\r\n"
	const end = "\r\n--b--\r\n"
	const ignored = "--b\r\nContent-Disposition: form-data; name=\"other\"\r\n\r\n"
	over := strings.Repeat("0", domain.QueryImageLimit+(64<<10)+1)
	large := domain.ProductViolation(413, "queryImages", "QUERY_IMAGE_TOO_LARGE")
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"missing", ignored + "ignored\r\n" + field + "field" + end, domain.ProductViolation(400, "file", "missing")},
		{"truncated", file + "no trailer", domain.ErrProductRequest},
		{"prefix", ignored + over + end, large},
		{"inside", ignored + strings.Repeat("x", 64<<10) + "\r\n" + file + over + end, large},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "multipart/form-data; boundary=b")
			r.ContentLength = -1
			err := (API{}).uploadQueryImage(httptest.NewRecorder(), r, usecase.ProductTarget{})
			if !reflect.DeepEqual(err, tc.want) {
				t.Fatalf("got %#v, want %#v", err, tc.want)
			}
		})
	}
}

func TestSpaceIndexBackendErrors(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000002"
	for _, tc := range []struct {
		text        bool
		failure     error
		status      int
		code, retry string
	}{
		{false, domain.ErrVectorPending, 503, "service_unavailable", "5"},
		{true, domain.ErrVectorPending, 503, "service_unavailable", "5"},
		{false, domain.VectorLimit{Estimated: 9, Limit: 8}, 413, "vector_space_quota_exceeded", ""},
		{false, domain.ErrVectorReservation, 503, "vector_space_quota_unavailable", ""},
		{false, domain.ErrVectorUsage, 503, "vector_space_quota_unavailable", ""},
		{true, domain.ErrVectorReservation, 503, "service_unavailable", ""},
		{true, errors.New("private upstream details"), 503, "service_unavailable", ""},
	} {
		opened := false
		svc := &usecase.Service{OpenIndex: func(_ context.Context, _ domain.SpaceIndex, write bool) (domain.SpaceIndexClient, error) {
			if write {
				t.Fatal("read operation opened for write")
			}
			opened = true
			return nil, tc.failure
		}}
		scope := domain.Object{"tenant_id": id, "knowledge_space_id": id}
		if tc.text {
			scope["index_version"] = "legacy"
		} else {
			scope["vector_space_id"] = "wiki"
			scope["dimension"] = 2
			scope["kind"] = "dense"
		}
		data, err := json.Marshal(domain.Object{"scope": scope, "operation": "get", "ids": []string{id}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/", strings.NewReader(string(data)))
		req.Header.Set("X-Knowledge-FS-Request-Id", id)
		w := httptest.NewRecorder()
		API{Service: svc}.spaceIndex(tc.text)(w, req)
		var result struct{ Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !opened || w.Code != tc.status || result.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body)
		}
		if w.Header().Get("Retry-After") != tc.retry || strings.Contains(w.Body.String(), "private") ||
			tc.text && w.Header().Get("X-Knowledge-FS-Request-Id") != id {
			t.Fatal(tc, w.Code, w.Header(), w.Body)
		}
	}
	req := httptest.NewRequest("POST", "/", nil)
	req.ContentLength = domain.SpaceIndexBytes + 1
	w := httptest.NewRecorder()
	API{}.spaceIndex(false)(w, req)
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body)
	}
}
