package domain

import "testing"

func TestPythonWorkflowHash(t *testing.T) {
	for raw, want := range map[string]string{
		`{}`:                        "bee82c5306a51999962caa2db6e7736b762f920a1c8f3ae006b11762b2a73982",
		`{"nodes":[],"edges":[]}`:   "27f5dd8b97a0933012c8e79d95d121949ca5f7c72ebd7f56d7d37767307d995e",
		`{"edges":[], "nodes": []}`: "27f5dd8b97a0933012c8e79d95d121949ca5f7c72ebd7f56d7d37767307d995e",
		`{"z":"汉\n😀<&/\u007f","a":[true,null,false,1e+16,1.0,-0.0,0.00001,1e-4,1000000000000000000000001,1.23e+15]}`: "0a29f3160354bbf925637058da5a0b1a56ac34fb19984805005c7fb663880776",
	} {
		if got, err := GraphHash([]byte(raw)); err != nil || got != want {
			t.Errorf("%s got %s, want %s: %v", raw, got, want, err)
		}
	}
	for _, invalid := range []string{"{}{}", "null", "[]", "{"} {
		if _, err := GraphHash([]byte(invalid)); err == nil {
			t.Error("accepted", invalid)
		}
	}
}
