package transport

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestCallLogDeliveryReadsBeforeHeaders(t *testing.T) {
	for _, tc := range []struct {
		reader        io.Reader
		size          int64
		status        int
		code, message string
	}{
		{iotest.ErrReader(fs.ErrNotExist), 3, 404, "not_found", "file_deleted"},
		{iotest.ErrReader(fs.ErrPermission), 3, 403, "forbidden", "permission_denied"},
		{strings.NewReader("ab"), 3, 403, "forbidden", "permission_denied"},
		{strings.NewReader("x"), 0, 403, "forbidden", "permission_denied"},
	} {
		w := httptest.NewRecorder()
		writeLogDelivery(w, domain.LogDelivery{Name: "hidden.txt", Size: tc.size}, tc.reader, -1)
		var out struct{ Code, Message string }
		if w.Code != tc.status || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Code != tc.code || out.Message != tc.message || w.Header().Get("Content-Disposition") != "" {
			t.Fatal(w.Code, w.Body, w.Header())
		}
	}
	for _, data := range []string{"", "值", strings.Repeat("peek", 2400)} {
		w := httptest.NewRecorder()
		file := domain.LogDelivery{Name: "file", Size: int64(len(data))}
		writeLogDelivery(w, file, iotest.OneByteReader(strings.NewReader(data)), -1)
		if w.Code != 200 || w.Body.String() != data || w.Header().Get("Content-Disposition") == "" {
			t.Fatalf("%d returned %d of %d bytes", w.Code, w.Body.Len(), len(data))
		}
	}
}
