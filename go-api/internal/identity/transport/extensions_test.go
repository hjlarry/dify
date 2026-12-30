package transport_test

import "testing"

func TestCodeBasedExtensionModules(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	const path = "/console/api/code-based-extension"
	f.expect("GET", path+"?module=moderation", "", nil, 401)
	f.expect("GET", path, "", jar, 422)
	for _, name := range []string{"moderation", "external_data_tool"} {
		got := payload(f.expect("GET", path+"?module="+name, "", jar, 200))
		data, ok := got["data"].([]any)
		if !ok || len(data) != 0 || got["module"] != name {
			t.Fatal(got)
		}
	}
	for _, name := range []string{"Moderation", "x", ""} {
		got := payload(f.expect("GET", path+"?module="+name, "", jar, 400))
		if got["code"] != "invalid_param" || got["message"] != "Extension Module "+name+" not found" {
			t.Fatal(got)
		}
	}
}
