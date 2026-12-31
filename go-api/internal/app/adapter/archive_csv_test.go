package adapter

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

// Synthetic Zstandard Parquet from the 1.21.1 WorkflowRunArchiver and an
// empty PyArrow table with an explicit two-column schema.
func TestArchiveArrowCSV(t *testing.T) {
	const header = `"title","total","price","elapsed","created"
`
	const body = `"'=danger",-1,-0.01,1,2026-12-01 03:04:05.000000
"中""文
",0,0.00,1e-7,2026-12-01 03:04:05.000001
,1,0.01,1.2e+10,2026-12-01 03:04:05.000002
`
	for _, tc := range []struct {
		name   string
		header bool
		want   string
	}{
		{"empty", true, ""}, {"header", true, `"name","number"
`}, {"logs", true, header + body}, {"logs", false, body},
	} {
		data, err := os.ReadFile("testdata/archive/" + tc.name + ".parquet")
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		opened := false
		wrote, err := writeArchiveTable(t.Context(), bytes.NewReader(data), int64(len(data)), func() (io.Writer, error) { opened = true; return &out, nil }, tc.header)
		if err != nil || wrote != (tc.name != "empty") || wrote != opened || out.String() != tc.want {
			t.Fatalf("%s %v %v %q", tc.name, wrote, err, out.String())
		}
	}
}

type failedArchiveWriter struct{}

func (failedArchiveWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestArchiveCSVWriteError(t *testing.T) {
	out := bufio.NewWriterSize(failedArchiveWriter{}, 8)
	if err := quotedArchiveCell(out, "=unexpected", true); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost error writing a quoted cell", err)
	}
	data, err := os.ReadFile("testdata/archive/logs.parquet")
	if err != nil {
		t.Fatal(err)
	}
	_, err = writeArchiveTable(t.Context(), bytes.NewReader(data), int64(len(data)), func() (io.Writer, error) { return failedArchiveWriter{}, nil }, true)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost error flushing export", err)
	}
}
