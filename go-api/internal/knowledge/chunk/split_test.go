package chunk

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Generated with 1.21.1 ParagraphIndexProcessor and ParentChildIndexProcessor
// using plain document text and no remote attachment downloads.
func TestLegacySplitter(t *testing.T) { compareSegments(t, "testdata/segments.json") }
func compareSegments(t *testing.T, path string) {
	t.Helper()
	var cases []struct {
		Text, Form string
		Rule       domain.Object
		Expected   []Chunk
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &cases) != nil || len(cases) == 0 {
		t.Fatal(path, err)
	}
	errors := 0
	for i, c := range cases {
		got, err := Split(t.Context(), c.Text, c.Form, c.Rule, 4000)
		if err != nil {
			t.Fatal(i, err)
		}
		if !reflect.DeepEqual(got, c.Expected) {
			errors++
			if errors <= 3 {
				for j := 0; j < min(len(got), len(c.Expected)); j++ {
					if !reflect.DeepEqual(got[j], c.Expected[j]) {
						t.Logf("case %d %s %v item %d got %q want %q", i, c.Form, c.Rule, j, got[j], c.Expected[j])
						break
					}
				}
				t.Log("length", i, len(got), len(c.Expected))
			}
		}
	}
	if errors != 0 {
		t.Fatal("different cases", errors, "of", len(cases))
	}
}
func TestCustomSplitLimits(t *testing.T) {
	for _, s := range []domain.Segmentation{{Tokens: 49}, {Tokens: 4001}, {Tokens: 80, Overlap: 80}} {
		if _, err := newSplitter(&s, false, 4000); err == nil {
			t.Fatal(s)
		}
	}
}
