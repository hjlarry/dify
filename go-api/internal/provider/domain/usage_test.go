package domain

import (
	"encoding/json"
	"testing"
)

func TestUsageFromDaemon(t *testing.T) {
	a, err := ReadUsage([]byte(`{"prompt_tokens":1,"completion_tokens":2,"prompt_unit_price":"0.02","total_price":0.1,"prompt_price":"1.1e-7","currency":"USD","latency":2.0}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadUsage([]byte(`{"total_tokens":7,"prompt_unit_price":"0.003","total_price":"0.2","prompt_price":0.0000004,"latency":1.0,"currency":"CNY"}`))
	if err != nil {
		t.Fatal(err)
	}
	u := a.Plus(b)
	if u.Total != 10 || u.TotalPrice != "0.3" || u.PromptPrice != "0.00000051" || u.PromptUnitPrice != "0.003" || u.Currency != "CNY" || u.Latency != 3 {
		t.Fatal(u)
	}
	for _, item := range []string{`"1e100000"`, `"Inf"`, `"NaN"`, `1.2e-4`, `-1`, `"/"`} {
		_, err = ReadUsage([]byte(`{"total_price":` + item + `}`))
		if (err == nil) != (item == "1.2e-4") {
			t.Fatal(item, err)
		}
	}
	raw, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := ReadUsage(raw); err != nil || v != u {
		t.Fatal(v, err)
	}
}
