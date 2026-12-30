package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestModelColumnDefaults(t *testing.T) {
	for _, tc := range []struct {
		stored    any
		retrieval string
	}{{nil, "multiple"}, {"", "multiple"}, {`{}`, "single"}, {`{"top_k":5}`, "single"}, {`{"retrieval_model":"multiple"}`, "multiple"}} {
		got, err := DecodeModelColumns(View{"dataset_configs": tc.stored}, true)
		if err != nil {
			t.Fatal(err)
		}
		if obj(got["dataset_configs"])["retrieval_model"] != tc.retrieval {
			t.Errorf("dataset_configs %v -> %v", tc.stored, got["dataset_configs"])
		}
		var want map[string]any
		if err = json.Unmarshal([]byte(`{
      "retriever_resource":{"enabled":true},
      "agent_mode":{"enabled":false,"strategy":null,"tools":[],"prompt":null},
      "sensitive_word_avoidance":{"enabled":false,"type":"","config":{}},
      "file_upload":{"image":{"enabled":false,"number_limits":3,"detail":"high","transfer_methods":["remote_url","local_file"]}}
    }`), &want); err != nil {
			t.Fatal(err)
		}
		for k, v := range want {
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("default %s = %v", k, got[k])
			}
		}
	}
	classic := ClassicModel{"suggested_questions": []any{}, "agent_mode": map[string]any{}, "pre_prompt": "", "retriever_resource": map[string]any{"enabled": false}}
	fields := classic.StorageFields()
	if len(fields) != 2 || fields["pre_prompt"] != "" || obj(fields["retriever_resource"])["enabled"] != false || len(classic) != 4 {
		t.Fatal(fields)
	}
	if _, err := DecodeModelColumns(View{"model": "["}, true); err == nil {
		t.Fatal("invalid stored JSON accepted")
	}
}
