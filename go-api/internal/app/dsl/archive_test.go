package dsl

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

func testIndex(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if name == "symlink" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if name != "dir/" {
			if _, err = w.Write(bytes.Repeat([]byte("a"), 4096)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestArchiveIndex(t *testing.T) {
	for _, names := range [][]string{nil, {"dir/"}, {"a/b"}, {"."}, {".."}, {"../data"}, {"abc\\x"}, {"a\x00b"}, {"tab\tname"}, {"é", "É"}, {"a", "a"}, {"SS", "ß"}, {"symlink"}} {
		b := testIndex(t, names...)
		if _, err := indexPackage(bytes.NewReader(b), int64(len(b)), 1<<16, 2); err == nil {
			t.Fatal(names)
		}
	}
	b := testIndex(t, "one", "two")
	for _, cfg := range []struct {
		size    int64
		entries int
		err     error
	}{{100, 2, ErrAgentSize}, {8191, 2, ErrAgentSize}, {8192, 1, ErrPackage}, {8192, 2, nil}} {
		members, err := indexPackage(bytes.NewReader(b), int64(len(b)), cfg.size, cfg.entries)
		if !errors.Is(err, cfg.err) {
			t.Fatal(cfg, err)
		}
		if err != nil {
			continue
		}
		f := members["two"]
		digest := describe("", bytes.Repeat([]byte("a"), 4096)).SHA
		for _, tc := range []struct {
			size, limit int64
			hash        string
			err         error
		}{{4096, 4096, digest, nil}, {4095, 4096, digest, ErrPackage}, {4096, 4096, "invalid", ErrPackage}, {4096, 4095, digest, ErrAgentSize}} {
			if err := copyMember(io.Discard, f, tc.size, tc.limit, tc.hash); !errors.Is(err, tc.err) {
				t.Fatal(tc, err)
			}
		}
	}
}

func TestPackageMapping(t *testing.T) {
	var got map[string]any
	for _, s := range []string{"a: 1\na: 2", "a: [1, 2, {3: x}]", "a: {true: x}", "a: {OFF: x}", "a: &base {x: 1}\nb: *base", "a: &base {x: 1}\nb: {<<: *base}", "a: 1\n---\nb: 2", "[1, 2]"} {
		if err := packageYAML([]byte(s), &got); err == nil {
			t.Fatal(s)
		}
	}
	if err := packageYAML([]byte("a: { 'true': ok, '3': [1,2] }\n'OFF': on\nquote: \"on\""), &got); err != nil || got["OFF"] != true || got["quote"] != "on" {
		t.Fatal(err)
	}
}
