package document

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestTextDocuments(t *testing.T) {
	extract := Extractor{}
	for _, tc := range []struct{ ext, media, body, want string }{
		{".md", "application/pdf", "# 内容", "# 内容"},
		{"", "text/plain; charset=utf-8", "café", "café"},
		{".json", "", `{"z":["\u4f60",true,{}],"a":null}`, "{\n  \"z\": [\n    \"你\",\n    true,\n    {}\n  ],\n  \"a\": null\n}"},
		{".yaml", "", "title: 中文\n---\nnext: 3", "title: 中文\n---\nnext: 3\n"},
		{".csv", "", "A,姓名\n1,\"李\n明\"\n", "| A | 姓名 |\n| - | -- |\n| 1 | 李 明 |\n"},
		{".properties", "", " ! notes  \r\n hello  = yes  \n other : value \nempty", "! notes\nhello: yes\nother: value\nempty: "},
		{"", "text/vtt", "WEBVTT\n\n00:00:00.100 --> 00:00:02.000\n<v Mike>Hello\n\n00:00:02.000 --> 00:00:04.000\n<v Mike>world", "Mike \"Hello world\""},
	} {
		got, err := extract.Extract(t.Context(), tc.ext, tc.media, []byte(tc.body))
		if err != nil || got != tc.want {
			t.Errorf("%s %q want %q %v", tc.ext, got, tc.want, err)
		}
	}
	for _, ext := range []string{".csvz", ".pdf", ".docx", ".xlsx", ".json", ".doc"} {
		if _, err := extract.Extract(t.Context(), ext, "text/plain", []byte("invalid")); err == nil {
			t.Fatal(ext)
		}
	}
	if _, err := extract.Extract(t.Context(), ".json", "", []byte(strings.Repeat("[", 1000)+strings.Repeat("]", 1000))); !errors.Is(err, ErrSize) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := extract.Extract(ctx, ".txt", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestOfficeDocuments(t *testing.T) {
	e := Extractor{}
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	f, err := z.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(f, `<w:document xmlns:w="word"><w:body><w:p><w:r><w:t>标题</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Header</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>a</w:t><w:br/><w:t>b</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:p><w:r><w:t>after</w:t></w:r></w:p></w:body></w:document>`)
	if err != nil || z.Close() != nil {
		t.Fatal("build document", err)
	}
	got, err := e.Extract(t.Context(), ".docx", "", data.Bytes())
	if err != nil || got != "标题\n| Header |\n| --- |\n| a<br>b |\n\nafter" {
		t.Fatalf("%q %v", got, err)
	}
	book := excelize.NewFile()
	defer func() { _ = book.Close() }()
	for cell, val := range map[string]any{"A1": "Header", "B1": "价格", "A2": "item", "B2": 25} {
		if err := book.SetCellValue("Sheet1", cell, val); err != nil {
			t.Fatal(err)
		}
	}
	file, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	got, err = e.Extract(t.Context(), ".xlsx", "", file.Bytes())
	if err != nil || got != "| Header | 价格 |\n| ------ | -- |\n| item | 25 |\n\n" {
		t.Fatalf("%q %v", got, err)
	}
	got, err = e.Extract(t.Context(), ".pdf", "", samplePDF())
	if err != nil || strings.TrimSpace(got) != "document contents" {
		t.Fatalf("%q %v", got, err)
	}
}

func samplePDF() []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	content := "BT /F1 12 Tf 70 700 Td (document contents) Tj ET\n"
	var offsets []int
	for i, object := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := b.Len()
	b.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return b.Bytes()
}

func TestUnstructuredPartition(t *testing.T) {
	var unexpected atomic.Int32
	var redirect atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/root/general/v0/general" || r.Header.Get("unstructured-api-key") != "secret" || r.Method != "POST" {
			unexpected.Add(1)
			w.WriteHeader(404)
			return
		}
		if redirect.Load() {
			http.Redirect(w, r, "/wrong", http.StatusTemporaryRedirect)
			return
		}
		f, h, err := r.FormFile("files")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(f)
		if err != nil || string(data) != "input" || h.Filename != "upload.doc" {
			t.Error(h, err)
		}
		_, _ = io.WriteString(w, `[{"text":"part A"},{"text":"part B"}]`)
	}))
	defer server.Close()
	for _, url := range []string{server.URL + "/root", server.URL + "/root/general/v0/general/"} {
		e, err := NewExtractor(url, "secret", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		redirect.Store(false)
		text, err := e.Extract(t.Context(), ".doc", "", []byte("input"))
		if err != nil || text != "part A\npart B" {
			t.Fatal(text, err)
		}
		redirect.Store(true)
		if _, err = e.Extract(t.Context(), ".doc", "", nil); err == nil || unexpected.Load() != 0 {
			t.Fatal(err, unexpected.Load())
		}
	}
}
