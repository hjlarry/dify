package keyword

import (
	"encoding/json"
	"os"
	"testing"
)

func TestOracleText(t *testing.T) {
	data, err := os.ReadFile("testdata/oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]string
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for text, want := range cases {
		got, err := OracleText(text)
		if err != nil || got != want {
			t.Errorf("%q: %q, want %q (%v)", text, got, want, err)
		}
	}
}
