package archive

import (
	"errors"
	"testing"
)

func TestLegacyMissing(t *testing.T) {
	rows := Snapshot{"one": {{"id": "1", "title": "hello"}, {"id": "2"}}, "two": {{"id": "3"}}}
	live := Snapshot{"one": {{"id": "1", "title": "hello"}}, "two": nil}
	missing, err := rows.Missing(live)
	if err != nil || len(missing["one"]) != 1 || missing["one"][0].String("id") != "2" || len(missing["two"]) != 1 {
		t.Fatal(missing, err)
	}
	if missing, err = rows.Missing(rows); err != nil || !missing.Empty() {
		t.Fatal(missing, err)
	}
	live["one"][0]["title"] = "changed"
	if _, err = rows.Missing(live); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
}
