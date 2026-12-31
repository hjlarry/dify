package blob

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestClickZettaVolumeLayout(t *testing.T) {
	v := clickVolume{kind: "table", tablePrefix: "dataset_", root: "dify_km"}
	for _, tc := range []struct{ key, clause, path string }{
		{"privkeys/user/key", "USER VOLUME", "dify_km/user/key"},
		{"upload_files/tenant/key", "USER VOLUME", "dify_km/tenant/key"},
		{"tools/tenant/x", "USER VOLUME", "dify_km/tenant/x"},
		{"ops_trace/a/b", "TABLE VOLUME dataset_ops_trace", "a/b"},
		{"dataset_abc/dir/new", "TABLE VOLUME dataset_abc", "dir/new"},
		{"dead-beef/chunk", "TABLE VOLUME `dataset_dead-beef`", "chunk"},
	} {
		p, err := v.resolve(tc.key)
		if err != nil || p.clause != tc.clause || p.physical != tc.path || p.logicalPrefix+strings.TrimPrefix(p.physical, p.physicalPrefix) != tc.key {
			t.Fatal(tc.key, p, err)
		}
	}
	if _, err := v.resolve("invalid name/child"); !errors.Is(err, ErrKey) {
		t.Fatal(err)
	}
	t.Setenv("STORAGE_TYPE", "clickzetta-volume")
	t.Setenv("CLICKZETTA_VOLUME_USERNAME", "")
	t.Setenv("CLICKZETTA_VOLUME_PASSWORD", "")
	t.Setenv("CLICKZETTA_VOLUME_INSTANCE", "")
	t.Setenv("CLICKZETTA_USERNAME", "test")
	t.Setenv("CLICKZETTA_PASSWORD", "fixture")
	t.Setenv("CLICKZETTA_INSTANCE", "local")
	t.Setenv("CLICKZETTA_VOLUME_SERVICE", "http://127.0.0.1:1")
	t.Setenv("CLICKZETTA_VOLUME_TYPE", "external")
	t.Setenv("CLICKZETTA_VOLUME_NAME", "test_volume")
	ctx := t.Context()
	s, err := Open(ctx, "")
	if err != nil || s.Kind() != "clickzetta-volume" {
		t.Fatal(err)
	}
	if err = s.Create(ctx, "privkeys/user/key", []byte("new")); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal("nonexclusive key creation", err)
	}
	if err = s.(io.Closer).Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLICKZETTA_VOLUME_NAME", "bad name")
	if _, err = Open(ctx, ""); !errors.Is(err, ErrKey) {
		t.Fatal(err)
	}
}

func TestVolumeTransferRequiresOneCompleteFile(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	v := &clickVolume{db: db, kind: "user", root: "dify_km"}
	ctx := t.Context()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	columns := []string{"source", "target", "source_size", "target_size", "status"}
	for _, rows := range []*sqlmock.Rows{
		sqlmock.NewRows(columns),
		sqlmock.NewRows(columns).AddRow("x", "y", 4, 4, "FAILED"),
		sqlmock.NewRows(columns).AddRow("x", "y", 4, 3, "SUCCEED"),
		sqlmock.NewRows(columns).AddRow("x", "y", 4, 4, "SUCCEED").AddRow("x", "y", 4, 4, "SUCCEED"),
	} {
		mock.ExpectQuery("PUT ? TO USER VOLUME FILE ?").WithArgs(sqlmock.AnyArg(), "dify_km/one ' two?").WillReturnRows(rows)
		if err := v.put(ctx, "one ' two?", strings.NewReader("data"), false); err == nil {
			t.Fatal("accepted partial transfer")
		}
	}
	mock.ExpectQuery("LIST USER VOLUME REGEXP = ?").WithArgs("^dify_km/data$").WillReturnError(errors.New("sensitive internal URL"))
	if _, err := v.size(ctx, "data"); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err = v.put(cancelCtx, "key", strings.NewReader("payload"), false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if remaining, err := os.ReadDir(dir); err != nil || len(remaining) != 0 {
		t.Fatal(remaining, err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeSharedCategoriesCannotBeEnumerated(t *testing.T) {
	v := &clickVolume{kind: "table", tablePrefix: "dataset_", root: "dify_km"}
	s := bucketStore{"clickzetta-volume", v}
	for _, root := range []string{"tools", "upload_files", "upload_files/tenant", "privkeys", "dataset_tools", "cache", "temp", "website_files"} {
		if _, err := s.ListTree(t.Context(), root); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("%s: %v", root, err)
		}
		if err := s.Visit(t.Context(), root, func([]string) error { t.Fatal(root); return nil }); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("%s: %v", root, err)
		}
	}
}

func TestGeneratedObjectsPreserveStoreCreationGuarantees(t *testing.T) {
	ctx := t.Context()
	local := Local{Root: t.TempDir()}
	key := "upload_files/tenant/91c964f2-d27d-442e-b710-ae558be093b6.txt"
	if err := SaveGenerated(ctx, local, key, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := SaveGeneratedFrom(ctx, local, key, strings.NewReader("two")); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if data, err := local.Read(ctx, key, 10); err != nil || string(data) != "one" {
		t.Fatal(string(data), err)
	}
	volume := bucketStore{"clickzetta-volume", &clickVolume{kind: "table", tablePrefix: "dataset_", root: "dify_km"}}
	for _, key := range []string{"privkeys/tenant/private.pem", "upload_files/../private.pem", "/absolute"} {
		if err := SaveGenerated(ctx, volume, key, []byte("x")); !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, ErrKey) {
			t.Fatalf("%s: %v", key, err)
		}
	}
	if err := volume.CreateFrom(ctx, key, strings.NewReader("three")); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
}
