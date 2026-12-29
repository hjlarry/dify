package transport

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestBundledAudioParameters(t *testing.T) {
	// Captured from ASRTool and TTSTool.get_runtime_parameters in 1.21.1.
	raw, err := os.ReadFile("testdata/audio_parameters.json")
	if err != nil {
		t.Fatal(err)
	}
	asr := audioSelections("asr", []object{{"provider": "example/test/test", "model": "listen"}})
	tts := audioSelections("tts", []object{{"provider": "example/test/test", "model": "speak", "model_properties": object{"voices": []any{object{"name": "Bob", "mode": "bob"}}}}})
	encoded, err := json.Marshal(append(asr, tts...))
	if err != nil {
		t.Fatal(err)
	}
	var want, got []object
	if json.Unmarshal(raw, &want) != nil || json.Unmarshal(encoded, &got) != nil || !reflect.DeepEqual(want, got) {
		t.Fatalf("mismatched audio options %s", encoded)
	}
}
