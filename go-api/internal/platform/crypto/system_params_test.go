package crypto_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestSystemOAuthClient(t *testing.T) {
	// Synthetic record produced by api/core/tools/utils/system_encryption.py.
	const record = "CYEaR5zKb/zFrH1vnGBhjB+UZzt7jLpefZhgnn9dPbQ8j3ig0SP3cgHidJY+I+8TTN7ENtVKRp8LcD0KCJ1BFm0ocwn/Y5Q3wf5icfjD+ZU="
	values, err := crypto.DecryptSystemParams("synthetic-test", record)
	if err != nil || values["client_id"] != "go-dify" || values["client_secret"] != "test-only" {
		t.Fatal("incompatible record", err)
	}
	if _, err = crypto.DecryptSystemParams("another-instance", record); err == nil {
		t.Fatal("accepted wrong deployment")
	}
	for _, v := range []string{"", "*", "dGVzdA=="} {
		if _, err = crypto.DecryptSystemParams("synthetic-test", v); err == nil {
			t.Fatal("invalid record")
		}
	}
}

func TestSystemOAuthRoundTrip(t *testing.T) {
	for _, bad := range []string{"", "[]", "null", "{}{}", "1", `{"bad":}`, "{\"x\":\"\xff\"}"} {
		if _, err := crypto.ParseSystemParams([]byte(bad)); err == nil {
			t.Fatal("invalid params accepted")
		}
	}
	params, err := crypto.ParseSystemParams([]byte(`{"client_id":9007199254740993,"client_secret":"演示","options":[null,{"enable":true}]}`))
	if err != nil || params["client_id"] != json.Number("9007199254740993") {
		t.Fatal("invalid client ID", err)
	}
	if _, err := crypto.EncryptSystemParams("", params); err == nil {
		t.Fatal("empty key accepted")
	}
	if _, err := crypto.EncryptSystemParams("key", nil); err == nil {
		t.Fatal("empty parameter object accepted")
	}
	last := ""
	for i := range 32 {
		params["length"] = string(make([]byte, i))
		for range 2 {
			encoded, err := crypto.EncryptSystemParams("test", params)
			if err != nil || encoded == last {
				t.Fatal("expected fresh envelope", err)
			}
			got, err := crypto.DecryptSystemParams("test", encoded)
			if err != nil || !reflect.DeepEqual(got, params) {
				t.Fatal("parameters changed", err)
			}
			last = encoded
		}
	}
}
