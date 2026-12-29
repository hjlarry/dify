package domain

import (
	"encoding/json"
	"testing"
)

func TestWebhookConversion(t *testing.T) {
	w, err := ParseWebhook([]byte(`{"method":"post","headers":[{"name":"X_Trace","required":true}],"params":[{"name":"flag","type":"boolean"},{"name":"id","type":"number"}],"body":[{"name":"values","type":"array[number]","required":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	headers := Fields{"X-Trace": "ok"}
	for _, id := range []string{"9007199254740993", "-9007199254740993", "1234567890123456789", "18446744073709551617"} {
		q := Fields{"id": id, "flag": "YeS", "untouched": "true"}
		body, err := DecodeFields([]byte(`{"values":[2,9007199254740993],"other":false}`))
		if err != nil {
			t.Fatal(err)
		}
		if err = w.Validate("POST", JSON, headers, q, body); err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(q["id"])
		if err != nil || string(got) != id || q["flag"] != true || q["untouched"] != "true" || body["other"] != false || body["values"].([]any)[1] != json.Number("9007199254740993") {
			t.Fatal(q, body, err)
		}
	}
	for _, v := range []string{"NaN", "inf", "-Infinity", "1e400", ""} {
		if err = w.Validate("POST", JSON, headers, Fields{"id": v}, Fields{"values": []any{}}); err == nil {
			t.Fatal(v)
		}
	}
	if err = w.Validate("POST", JSON, headers, nil, Fields{"values": []any{json.Number("12"), true}}); err == nil || err.Error() != "Parameter 'values' validation failed: Expected array of numbers, got list" {
		t.Fatal(err)
	}
	for _, s := range []string{`{"headers":[{"name":"a","type":"boolean"}]}`, `{"params":[{"name":"a","type":"file"}]}`, `{"status_code":700}`} {
		if _, err = ParseWebhook([]byte(s)); err == nil {
			t.Fatal(s)
		}
	}
}
