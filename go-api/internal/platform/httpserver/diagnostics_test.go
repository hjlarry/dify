package httpserver

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDiagnosticThreads(t *testing.T) {
	raw := []byte("goroutine 42 [select]:\nexample.io/pkg.(*Client).Start(0xabcd, 0xdecaf)\n\t/private/path:42\ncreated by parent\n\ngoroutine 7 [sleep]:\ntime.Sleep(0x101)\n\t/usr/go/runtime/time.go:1\n")
	got := threadSnapshot(raw)
	if len(got) != 2 || got[0].Name != "pkg.(*Client).Start" || got[0].ID != 42 || got[1].Name != "time.Sleep" {
		t.Fatal(got)
	}
	recorder := httptest.NewRecorder()
	Threads(recorder, httptest.NewRequest("GET", "/threads", nil))
	var body struct {
		PID     int            `json:"pid"`
		Count   int            `json:"thread_num"`
		Threads []activeThread `json:"threads"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.PID != os.Getpid() || body.Count != len(body.Threads) || body.Count == 0 {
		t.Fatal(body, err)
	}
	seen := map[uint64]bool{}
	for _, g := range body.Threads {
		if seen[g.ID] || g.Name == "" || !g.Alive || strings.ContainsAny(g.Name, "/\n\t") || strings.Contains(g.Name, "0x") {
			t.Fatal(g)
		}
		seen[g.ID] = true
	}
}
