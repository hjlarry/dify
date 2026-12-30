package acceptance_test

import (
	"crypto/sha256"
	"encoding/base64"
	"maps"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeFSObjectJourney(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=service")
	const base = "/inner/api/knowledge-fs/storage/"
	const key = "namespace/1.txt"
	const path = base + "object?key=" + key
	const hashHeader = "X-Knowledge-FS-Checksum-Sha256"
	const metaHeader = "X-Knowledge-FS-Metadata"
	const body = `"小册子"`
	digest := sha256.Sum256([]byte(body))
	sum := base64.StdEncoding.EncodeToString(digest[:])
	auth := map[string]string{"X-Inner-Api-Key": "service"}
	headers := maps.Clone(auth)
	headers[metaHeader] = base64.RawURLEncoding.EncodeToString([]byte(`{"category":"中文","source_path":"never-authoritative"}`))
	headers["X-Knowledge-FS-Content-Type"] = "text/plain"
	headers[hashHeader] = sum
	stop := d.start("api")
	d.service("", "GET", base+"health", nil, 404)
	if d.json("", "GET", base+"health", nil, 200, auth)["ok"] != true {
		t.Fatal("unhealthy")
	}
	d.service("", "GET", path, nil, 404, auth)
	for _, p := range []string{"object?key=../outside", "object?key=xx&other=bad", "objects?limit=0", "objects?limit=101", "objects?prefix=n&cursor=z"} {
		if d.json("", "GET", base+p, nil, 400, auth)["code"] != "knowledge_fs_object_storage_invalid_request" {
			t.Fatal(p)
		}
	}
	bad := maps.Clone(headers)
	bad[metaHeader] = base64.RawURLEncoding.EncodeToString([]byte(`{"invalid":null}`))
	d.service("", "PUT", path, "小册子", 400, bad)
	if d.json("", "PUT", path, "wrong", 422, headers)["code"] != "knowledge_fs_object_checksum_mismatch" {
		t.Fatal("accepted mismatched body")
	}
	saved := d.json("", "PUT", path, "小册子", 200, headers)
	if saved["sizeBytes"] != float64(len(body)) || saved["contentType"] != "text/plain" || saved["checksumSha256Base64"] != sum || saved["metadata"].(object)["category"] != "中文" {
		t.Fatal(saved)
	}
	d.service("", "PUT", base+"object?key=namespace/2", true, 200, auth)
	stop()
	d.start("api")
	got, h := d.service("", "GET", path, nil, 200, auth)
	if string(got) != body || h.Get(hashHeader) != sum || h.Get("Content-Type") != "text/plain" {
		t.Fatal(h, string(got))
	}
	metadata := d.json("", "GET", base+"object/metadata?key="+key, nil, 200, auth)
	page := d.json("", "GET", base+"objects?limit=1&prefix=namespace/", nil, 200, auth)
	if !reflect.DeepEqual(saved, metadata) || page["nextCursor"] != key || !reflect.DeepEqual(page["objects"], []any{saved}) {
		t.Fatal(metadata, page)
	}
	d.service("", "DELETE", path, nil, 404)
	d.service("", "DELETE", path, nil, 204, auth)
	d.service("", "DELETE", path, nil, 204, auth)
	if d.json("", "GET", path, nil, 404, auth)["code"] != "knowledge_fs_object_not_found" {
		t.Fatal("deleted object")
	}
}
