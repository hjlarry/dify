package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAgentCallReplayFingerprint(t *testing.T) {
	const a = "12345678-0000-4000-8000-123456789abc"
	const b = "87654321-0000-4000-8000-123456789abc"
	// Python 1.21.1 _request_fingerprint for a fresh, continued and temporary call.
	for _, tc := range []struct {
		r        CallRequest
		expected string
	}{
		{CallRequest{Target: CallTarget{"dify", a}, TaskName: "ignored"}, "01321622605deeaf69a2864a726d2c508878d45bb76ec9e7473e5574854f8025"},
		{CallRequest{Target: CallTarget{"dify", a}, Input: json.RawMessage(`{"z":"<>","x":["画中画",1.0,1e-5]}`), Materials: []string{"doc"}, Previous: b, Format: "json_object"}, "7fc110f707e87ad325ff5a133dd697f3155940a4fb335066390eb2746b0b52b2"},
		{CallRequest{Target: CallTarget{"temporary", a}, Input: "标题", TaskName: " 资料 "}, "d9c3228d104ae209ef3a4b2a3fa6e8cbf2f5826c1747a9e67396b378a2241eb0"},
	} {
		tc.r.Key = "request"
		got, err := tc.r.Prepare()
		if err != nil || got.Key != "" || got.Fingerprint != tc.expected || got.Materials == nil || len(got.Digest) != 64 {
			t.Fatal(err, got.Fingerprint)
		}
	}
	valid := CallRequest{Key: "key", Target: CallTarget{"dify", a}}
	for _, mutate := range []func(*CallRequest){
		func(r *CallRequest) { r.Key = " " },
		func(r *CallRequest) { r.Target.ID = strings.ToUpper(a) },
		func(r *CallRequest) { r.Previous = "bad" },
		func(r *CallRequest) { r.Input = json.Number("1e500") },
		func(r *CallRequest) { r.Format = "xml" },
		func(r *CallRequest) { r.Materials = make([]string, 101) },
	} {
		r := valid
		mutate(&r)
		if _, err := r.Prepare(); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
}

func TestAgentCallLogPrivacy(t *testing.T) {
	private := map[string]any{"authHeader": "example", "dispatch_token": "example", "nested": []any{map[string]any{"ticket": "example"}, "Basic example", "https://user:example@sample.org/?secret=example", "capability=example", `{"storage_key":"example","user":"alice"}`}}
	raw, _ := json.Marshal(CallLogValue(private))
	if strings.Contains(string(raw), "example") || !strings.Contains(string(raw), "alice") || private["dispatch_token"] != "example" {
		t.Fatal("log privacy")
	}
	label := temporaryTaskName(" 处理 " + strings.Repeat("文", 80))
	if utf8.RuneCountInString(label) != 64 || strings.Contains(temporaryTaskName("password=private"), "private") {
		t.Fatal(label)
	}
}

func TestCallTaskTitle(t *testing.T) {
	for input, want := range map[string]string{
		`{"task":"  查一下\n隐私","password":"do not show"}`: "查一下",
		`{"text":"hidden"}`: "",
		`"{\"task\":\"check token=test\",\"secret\":\"private\"}"`: "check token=[redacted]",
		`"[1,2]"`:              "",
		`"report\u2028second"`: "report",
		`{"task":123}`:         "",
	} {
		if got := CallTaskTitle([]byte(input)); got != want {
			t.Fatal(got, want)
		}
	}
}
