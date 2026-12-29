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

func TestCompactASCII(t *testing.T) {
	raw := json.RawMessage(`{"计量":[{"id":"项目😀","pages":1.0,"delta":1e-6}],"type":"a: b, c"}`)
	got, err := CompactASCII(raw)
	if err != nil || got != `{"type":"a: b, c","\u8ba1\u91cf":[{"delta":1e-06,"id":"\u9879\u76ee\ud83d\ude00","pages":1.0}]}` {
		t.Fatal(got, err)
	}
}
