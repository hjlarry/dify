package httpserver

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"testing"
)

func TestOpenFolderLimit(t *testing.T) {
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	for i := range 1010 {
		part, err := form.CreateFormFile(fmt.Sprintf("files[scripts/%d]", i), "part")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("body")); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.WriteField("draft_hash", `"2"`); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ parts, limit, want int }{
		{1011, b.Len(), 200}, {1010, b.Len(), 413}, {1011, b.Len() / 2, 413},
	} {
		req := httptest.NewRequest("POST", "/", bytes.NewReader(b.Bytes()))
		req.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		body, ok := ReadOpenFolder(w, req, "Test", "files", int64(tc.limit), tc.parts)
		if ok != (tc.want == 200) || w.Code != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if ok {
			files, _ := body.Take("files", true)
			if len(files.(map[string]any)) != 1010 || body.StringDefault("draft_hash", "", 1) != "2" || !body.Valid(w) {
				t.Fatal(w.Body.String())
			}
		}
	}
}
