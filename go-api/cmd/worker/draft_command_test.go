package main

import (
	"io"
	"strings"
	"testing"
)

func TestDraftCleanupFlags(t *testing.T) {
	for _, raw := range []string{"--max-apps=0", "--batch-size=0", "--batch-size=-1", "--batch-size=2147483648", "--dry-run yes"} {
		if _, err := parseDraftCleanup(strings.Fields(raw), io.Discard); err == nil {
			t.Fatal(raw)
		}
	}
	o, err := parseDraftCleanup([]string{"-f", "--max-apps=2"}, io.Discard)
	if err != nil || !o.force || o.max != 2 || o.batch != 1000 || o.dry {
		t.Fatal(o, err)
	}
	for answer, allow := range map[string]bool{"": false, "no": false, "maybe": false, "yep": false, "  y\n": true, "YES": true} {
		if err := confirmOperator(t.Context(), strings.NewReader(answer), io.Discard, "proceed?"); (err == nil) != allow {
			t.Fatal(answer, err)
		}
	}
}
