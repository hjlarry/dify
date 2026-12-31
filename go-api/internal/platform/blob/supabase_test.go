package blob_test

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestSupabaseStoragePolicies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only" || r.Header.Get("apikey") != "test-only" {
			t.Error("missing credentials")
		}
		switch r.URL.Path {
		case "/storage/v1/bucket/public":
			_, _ = io.WriteString(w, `{"id":"public","public":true}`)
		case "/storage/v1/bucket/private":
			_, _ = io.WriteString(w, `{"id":"private","public":false}`)
		case "/storage/v1/object/private/key":
			switch r.Method {
			case http.MethodPost:
				if r.ContentLength != 0 || len(r.TransferEncoding) > 0 || r.Header.Get("x-upsert") != "false" {
					t.Error("invalid empty conditional write")
				}
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"statusCode":"409","error":"Duplicate","code":"KeyAlreadyExists"}`)
			case http.MethodGet:
				w.WriteHeader(403)
				_, _ = io.WriteString(w, `{"error":"not_found"}`)
			}
		case "/storage/v1/object/info/private/key":
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"statusCode":"404","error":"not_found","code":"NoSuchKey"}`)
		case "/storage/v1/object/list/private":
			var request struct {
				Prefix string
				Limit  int
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Limit != 100 {
				t.Error("invalid request")
			}
			switch request.Prefix {
			case "files":
				_, _ = io.WriteString(w, `[{"name":"one","id":"1"},{"name":"folder","id":null}]`)
			case "files/folder":
				_, _ = io.WriteString(w, `[{"name":"../outside","id":"other"}]`)
			default:
				t.Error("wrong prefix")
			}
		default:
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	t.Setenv("STORAGE_TYPE", "supabase")
	t.Setenv("SUPABASE_URL", server.URL+"/")
	t.Setenv("SUPABASE_API_KEY", "test-only")
	t.Setenv("SUPABASE_BUCKET_NAME", "public")
	ctx := t.Context()
	if _, err := blob.Open(ctx, ""); err == nil {
		t.Fatal("unsafe private key storage")
	}
	t.Setenv("SUPABASE_BUCKET_NAME", "private")
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Create(ctx, "key", nil); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if _, err = s.Size(ctx, "key"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = s.Read(ctx, "key", 10); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if keys, err := s.ListTree(ctx, "files"); !errors.Is(err, blob.ErrKey) || keys != nil {
		t.Fatal(keys, err)
	}
}
