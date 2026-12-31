//go:build storageinterop

package blob_test

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestSupabaseStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("SUPABASE_URL"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "supabase" {
		t.Fatal("use loopback Supabase fixture")
	}
	crossRead(t, "supabase")
	t.Setenv("SUPABASE_BUCKET_NAME", os.Getenv("SUPABASE_BUCKET_NAME")+"-fresh")
	ready := make(chan error, 2)
	ctx := t.Context()
	for range cap(ready) {
		go func() { _, err := blob.Open(ctx, ""); ready <- err }()
	}
	for range cap(ready) {
		if err := <-ready; err != nil {
			t.Error(err)
		}
	}
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Create(ctx, "upload_files/empty.txt", nil); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Size(ctx, "upload_files/empty.txt"); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestOBSStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("HUAWEI_OBS_SERVER"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "huawei-obs" {
		t.Fatal("use loopback OBS fixture")
	}
	crossRead(t, "huawei-obs")
}

func TestCOSStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("TENCENT_COS_CUSTOM_DOMAIN"), "127.0.0.1:") || os.Getenv("TENCENT_COS_SCHEME") != "http" || os.Getenv("STORAGE_TYPE") != "tencent-cos" {
		t.Fatal("use loopback COS fixture")
	}
	crossRead(t, "tencent-cos")
}

func TestBOSStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("BAIDU_OBS_ENDPOINT"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "baidu-obs" {
		t.Fatal("use loopback BOS fixture")
	}
	crossRead(t, "baidu-obs")
}

func TestTOSStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("VOLCENGINE_TOS_ENDPOINT"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "volcengine-tos" {
		t.Fatal("use loopback TOS fixture")
	}
	crossRead(t, "volcengine-tos")
}

func TestAliyunStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("ALIYUN_OSS_ENDPOINT"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "aliyun-oss" {
		t.Fatal("use loopback OSS fixture")
	}
	crossRead(t, "aliyun-oss")
}

func TestOCIStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("OCI_ENDPOINT"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "oci-storage" {
		t.Fatal("use isolated loopback S3")
	}
	crossRead(t, "oci-storage")
}

func TestAzureStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("AZURE_BLOB_ACCOUNT_URL"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "azure-blob" {
		t.Fatal("use the isolated Azurite fixture")
	}
	crossRead(t, "azure-blob")
}

func TestGoogleStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("STORAGE_EMULATOR_HOST"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "google-storage" {
		t.Fatal("use isolated fake-gcs-server")
	}
	crossRead(t, "google-storage")
	// Cross the SDK's 8 MiB resumable upload boundary.
	s, err := blob.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("gcs-data", 1<<20) + "tail"
	if err = s.CreateFrom(t.Context(), "large/object", strings.NewReader(source)); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Read(t.Context(), "large/object", int64(len(source))); err != nil || string(b) != source {
		t.Fatal(len(b), err)
	}
	if err = s.Create(t.Context(), "large/object", []byte(source)); !errors.Is(err, os.ErrExist) {
		t.Fatal("resumable upload did not preserve original", err)
	}
}

func crossRead(t *testing.T, kind string) {
	t.Helper()
	ctx := t.Context()
	store, err := blob.Open(ctx, "")
	if err != nil || store.Kind() != kind {
		t.Fatal(err)
	}
	roundTrip(t, store)
	original := "upload_files/tenant/原件 + %.txt"
	if kind == "supabase" {
		// The Storage API rejects Unicode object keys, including via the old client.
		original = "upload_files/tenant/7f19e9ec-5256-4fa7-93dc-8f5489e5b13e.txt"
	}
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
