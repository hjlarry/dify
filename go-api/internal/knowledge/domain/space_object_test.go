package domain

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSpaceObjectRecord(t *testing.T) {
	const key = "namespaces/tenant/spaces/kb/0/手册📘"
	const checksum = "bjQLnP+zepicpUTmu3gKLHiQHT+zNzh2hRGjBhevoB0="
	if SpaceSidecarPath(key) != "knowledge-fs/object-metadata/da/26/da268f3ef5cb2f2679d72bfad0a79b2043f5620613a53c18bdc17e33701db1eb.json" {
		t.Fatal("incompatible digest path")
	}
	sha := checksum
	m, err := NewSpaceObject("  "+key, []byte{0}, map[string]string{"tenant_id": "tenant"}, nil, &sha)
	if err != nil || m.Key != key || m.Checksum != checksum || m.Size != 1 {
		t.Fatal(m, err)
	}
	for _, source := range []string{"", "upload_files/tenant/photo.png"} {
		m.Source = source
		raw, err := m.Sidecar()
		if err != nil || !strings.Contains(string(raw), `\u624b\u518c\ud83d\udcd8`) {
			t.Fatalf("%s: %v", raw, err)
		}
		restored, err := ReadSpaceSidecar(key, raw)
		if err != nil || !reflect.DeepEqual(restored, m) {
			t.Fatal(err, restored)
		}
		if _, err := ReadSpaceSidecar(key+"other", raw); !errors.Is(err, ErrSpaceCorrupt) {
			t.Fatal("foreign metadata", err)
		}
		payload, _ := json.Marshal(restored)
		if strings.Contains(string(payload), "source") || strings.Contains(string(payload), "upload_files/") {
			t.Fatal("returned physical path")
		}
	}
	sha = "bad"
	if _, err := NewSpaceObject(key, nil, m.Metadata, nil, &sha); !errors.Is(err, ErrSpaceObjectRequest) {
		t.Fatal(err)
	}
	sha = checksum
	if _, err := NewSpaceObject(key, nil, m.Metadata, nil, &sha); !errors.Is(err, ErrSpaceChecksum) {
		t.Fatal(err)
	}
}

func TestSpaceObjectIsolation(t *testing.T) {
	for _, key := range []string{"", ".", "..", "/root", "xx//b", "xx/../a", "a/", "file\\key", "a\x00b", strings.Repeat("测", 342)} {
		if _, err := SpaceObjectKey(key); err == nil {
			t.Fatalf("accepted %q", key)
		}
	}
	obj, _ := NewSpaceObject("namespaces/tenant/spaces/kb/source", []byte("data"), map[string]string{"tenant_id": "tenant"}, nil, nil)
	obj.Source = "upload_files/tenant/file"
	raw, _ := obj.Sidecar()
	for before, after := range map[string]string{
		"upload_files/tenant/file": "upload_files/other/file", "tenant/file": "tenant/../other",
		`"version":2`: `"version":1`, `"size_bytes":4`: `"size_bytes":null`,
		`"content_type":null`:  `"content_type":"text/plain\r\nother"`,
		`"tenant_id":"tenant"`: `"tenant_id":null`, `"source_path"`: `"missing"`,
	} {
		if _, err := ReadSpaceSidecar(obj.Key, []byte(strings.ReplaceAll(string(raw), before, after))); !errors.Is(err, ErrSpaceCorrupt) {
			t.Fatal(before, err)
		}
	}
	obj.Metadata["tenant_id"] = "other"
	obj.Source = "upload_files/other/file"
	if _, err := obj.Sidecar(); !errors.Is(err, ErrSpaceObjectRequest) {
		t.Fatal(err)
	}
}
