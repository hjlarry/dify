package adapter

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestDatasourceResponse(t *testing.T) {
	for _, tc := range []struct{ op, raw, want string }{
		{domain.DocumentPages, `{"next_cursor":"top","result":[{"next_cursor":"space","total":1,"pages":[{"page_id":"x","page_name":"doc","type":"page","has_children":true,"last_edited_time":"now","extra":false}]}]}`,
			`{"next_cursor":"top","result":[{"next_cursor":"space","total":1,"workspace_id":null,"workspace_icon":null,"workspace_name":null,"pages":[{"page_id":"x","page_name":"doc","type":"page","has_children":true,"last_edited_time":"now","parent_id":null,"page_icon":null}]}]}`},
		{domain.WebsiteCrawl, `{"result":{"status":"pending"}}`, `{"result":{"status":"pending","web_info_list":[],"total":0,"completed":0}}`},
		{domain.DocumentContent, `{"type":"json","message":{"pages":[1]}}`, `{"type":"json","message":{"json_object":{"pages":[1]},"suppress_output":false},"meta":null}`},
		{domain.DocumentContent, `{"type":"blob_chunk","message":{"id":"a","blob":"YWI=","total_length":2,"sequence":1,"end":true}}`,
			`{"type":"blob_chunk","message":{"id":"a","blob":"ab","total_length":2,"sequence":1,"end":true},"meta":null}`},
		{domain.DriveDownload, `{"type":"blob_chunk","message":{"id":"a","blob":"AP8=","total_length":2,"sequence":1,"end":true},"meta":{"mime_type":"app/test","remote_metadata":{"etag":"W/123","version_id":"ver","bad":true}}}`,
			`{"type":"blob_chunk","message":{"id":"a","blob":"AP8=","total_length":2,"sequence":1,"end":true},"meta":{"mime_type":"app/test","remote_metadata":{"version_id":"ver"}}}`},
		{domain.DriveBrowse, `{"result":[{"files":[{"id":"f","type":"file","name":"a","size":0,"remote_metadata":{"version_id":"null","etag":"W/a"}}]}]}`,
			`{"result":[{"bucket":null,"files":[{"id":"f","type":"file","name":"a","size":0,"remote_metadata":null}],"is_truncated":false,"next_page_parameters":null}]}`},
		{domain.DriveBrowse, `{"result":[{"files":[{}]}]}`, ""},
		{domain.DocumentPages, `{"result":[{"pages":[{}],"total":1}]}`, ""},
		{domain.WebsiteCrawl, `{"result":{"status":"done","web_info_list":[{"text":"bad"}]}}`, ""},
		{domain.DriveDownload, `{"type":"blob_chunk","message":{"blob":"Zg=="}}`, ""},
	} {
		got, err := sourceResponse(tc.op, []byte(tc.raw))
		if tc.want == "" {
			if err != domain.ErrProtocol {
				t.Errorf("accepted %s", tc.raw)
			}
			continue
		}
		data, e := json.Marshal(got)
		var actual, want any
		if err != nil || e != nil || json.Unmarshal(data, &actual) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || !reflect.DeepEqual(actual, want) {
			t.Errorf("%s got %s, %v want %s", tc.op, data, err, tc.want)
		}
	}
}

func TestDatasourceVersionEvidence(t *testing.T) {
	for _, value := range []string{"", "  ", "\t", "id\x7f", strings.Repeat("あ", 1025)} {
		if got := driveMetadata(domain.Object{"version_id": value, "etag": value}); got != nil {
			t.Fatal(got)
		}
	}
	for _, stamp := range []string{"2025-02-29T03:00:00Z", "2024-02-29T00:00:00+24:00", "2024-02-29T00:00:00", "0000-01-01T00:00:00Z"} {
		if got := driveMetadata(domain.Object{"modified_time": stamp, "checksum": domain.Object{"algorithm": "sha256", "value": strings.Repeat("x", 64)}}); got != nil {
			t.Fatal(got)
		}
	}
	meta := domain.Object{"version_id": "v", "etag": "etag", "modified_time": "2024-02-29T00:00:00.008Z", "checksum": domain.Object{"algorithm": "md5", "value": strings.Repeat("AB", 16)}}
	got := driveMetadata(meta)
	meta["checksum"].(domain.Object)["value"] = strings.Repeat("ab", 16)
	if !reflect.DeepEqual(got, meta) {
		t.Fatal(got)
	}
}
