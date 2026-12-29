package pyjson

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCompactSorted(t *testing.T) {
	value := map[string]any{"b": "\x7f\u2028<&你好😀", "a": json.RawMessage(`{"x":1E+16,"a":[0.00001,1.0,-0,-0.0,true,null,"\t\""]}`)}
	got, err := CompactSorted(value)
	want := `{"a":{"a":[1e-05,1.0,0,-0.0,true,null,"\t\""],"x":1e+16},"b":"` + "\x7f\u2028" + `<&你好😀"}`
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	for _, bad := range []any{math.NaN(), json.Number("1e99999"), json.RawMessage("nan")} {
		if _, err := CompactSorted(bad); err == nil {
			t.Fatal("invalid number")
		}
	}
}
