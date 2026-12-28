package keyword

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestDifyJieba(t *testing.T) {
	b, err := os.ReadFile("testdata/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text  string
		Limit int
		Want  []string
	}
	if err = json.Unmarshal(b, &cases); err != nil || len(cases) != 45 {
		t.Fatal(err, len(cases))
	}
	for _, tc := range cases {
		got, err := Extract(tc.Text, tc.Limit)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.Want) {
			t.Errorf("%q k=%d got %v want %v", tc.Text, tc.Limit, got, tc.Want)
		}
	}
}
