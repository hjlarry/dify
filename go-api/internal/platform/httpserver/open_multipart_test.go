package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenMultipartBody(t *testing.T) {
	for _, tc := range []struct {
		text    map[string]string
		names   []string
		limit   int64
		message string
	}{
		{map[string]string{"inputs": `{"n":9007199254740993}`, "query": `"how?"`}, []string{"files[doc]", "files[pages][]", "files[pages][]", "attachments[]"}, 4096, ""},
		{map[string]string{"query": "how?"}, nil, 4096, "query: part must be JSON text"},
		{map[string]string{"inputs": "{} {}"}, nil, 4096, "inputs: part must be JSON text"},
		{map[string]string{"files": "{}"}, nil, 4096, "files: takes file parts, not JSON text"},
		{nil, []string{"files[doc][bad]"}, 4096, "file parts are named"},
		{nil, []string{"inputs[b]"}, 4096, "inputs does not take a file"},
		{nil, []string{"files[x]", "files[x]"}, 4096, "name it files[x][] for a list"},
		{nil, []string{"files[x]", "files[x][]"}, 4096, "given more than once"},
		{nil, []string{"files", "files[x]"}, 4096, "given more than once"},
		{nil, []string{"files[x]"}, 124, "request_entity_too_large"},
	} {
		var buf bytes.Buffer
		mp := multipart.NewWriter(&buf)
		for key, v := range tc.text {
			if err := mp.WriteField(key, v); err != nil {
				t.Fatal(err)
			}
		}
		for i, n := range tc.names {
			f, err := mp.CreateFormFile(n, "a.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte{byte(i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := mp.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/?query=override", &buf)
		r.Header.Set("Content-Type", mp.FormDataContentType())
		w := httptest.NewRecorder()
		b, ok := ReadOpenBody(w, r, "Run", tc.limit, "files", "attachments")
		if tc.message != "" {
			code := 422
			if tc.limit == 124 {
				code = 413
			}
			if ok || w.Code != code || !strings.Contains(w.Body.String(), tc.message) {
				t.Fatal(tc, w.Code, w.Body.String())
			}
			continue
		}
		if !ok {
			t.Fatal(w.Body.String())
		}
		q := b.String("query", true, 0)
		inp, _ := b.Take("inputs", true)
		parts, _ := b.Take("files", true)
		files := parts.(map[string]any)
		attach, _ := b.Take("attachments", true)
		if !b.Valid(w) || *q != "how?" || inp.(map[string]any)["n"] != json.Number("9007199254740993") {
			t.Fatal(b, q, inp)
		}
		pages := files["pages"].([]any)
		for i, item := range []any{files["doc"], pages[0], pages[1], attach.([]any)[0]} {
			f, err := item.(*multipart.FileHeader).Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(f)
			_ = f.Close()
			if err != nil || !bytes.Equal(data, []byte{byte(i)}) {
				t.Fatal(i, data, err)
			}
		}
	}
}
