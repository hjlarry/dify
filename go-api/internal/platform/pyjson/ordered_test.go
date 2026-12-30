package pyjson

import "testing"

func TestOrdered(t *testing.T) {
	for raw, want := range map[string]string{
		`{"z":"a\u4e2d","a":1,"k":[-0,1.0,true,null,1.2e20],"a":"last"}`: `{"z": "a中", "a": "last", "k": [0, 1.0, true, null, 1.2e+20]}`,
		`{"bad":"\uD834"}`:                         `{"bad":"\uD834"}`,
		`{"lo":"\ude00"}`:                          `{"lo":"\ude00"}`,
		`{"x":"\ufffd\ud83d\ude00","a":"\\uD830"}`: `{"x": "�😀", "a": "\\uD830"}`,
		`{"x": `: `{"x": `,
	} {
		if got, removed := Ordered(raw, ""); got != want || removed {
			t.Errorf("%q -> %q, want %q", raw, got, want)
		}
	}
	got, removed := Ordered(`{"z":2,"sys\u002evalue":[1,2],"a":{"sys.q":true}}`, "sys.")
	if !removed || got != `{"z": 2, "a": {"sys.q": true}}` {
		t.Fatal(removed, got)
	}
}
