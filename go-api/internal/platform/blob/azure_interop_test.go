//go:build storageinterop

package blob_test

import (
	"errors"
	"fmt"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestAzureStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("AZURE_BLOB_ACCOUNT_URL"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "azure-blob" {
		t.Fatal("use the isolated Azurite fixture")
	}
	ctx := t.Context()
	store, err := blob.Open(ctx, "")
	if err != nil || store.Kind() != "azure-blob" {
		t.Fatal(err)
	}
	roundTrip(t, store)
	const original = "upload_files/tenant/原件 + %.txt"
	if b, err := store.Read(ctx, original, 128); err != nil || string(b) != "from python" {
		t.Fatal(string(b), err)
	}
	if err = store.Create(ctx, original, []byte("wrong")); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err = store.Replace(ctx, original, []byte("from go")); err != nil {
		t.Fatal(err)
	}
	const key = "privkeys/test/private.pem"
	created := make(chan error, 8)
	for range cap(created) {
		go func() { created <- store.CreateFrom(ctx, key, strings.NewReader("test-only data")) }()
	}
	count := 0
	for range cap(created) {
		if err := <-created; err == nil {
			count++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	for i := range 105 {
		if err := store.Create(ctx, fmt.Sprintf("files/%03d", i), []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Create(ctx, "files/sub/nested", []byte("child")); err != nil {
		t.Fatal(err)
	}
	var direct []string
	if err = store.Visit(ctx, "files", func(names []string) error { direct = append(direct, names...); return nil }); err != nil || len(direct) != 105 || !slices.Contains(direct, "104") {
		t.Fatal(err, len(direct))
	}
	keys, err := store.ListTree(ctx, "files")
	if err != nil || len(keys) != 106 || !slices.Contains(keys, "files/sub/nested") {
		t.Fatal(err, len(keys))
	}
}
