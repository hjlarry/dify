package migration

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestScriptedSelection(t *testing.T) {
	tpl := Template()
	raw, err := json.Marshal(tpl)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseSelection(raw)
	if err != nil || !reflect.DeepEqual(v, tpl) {
		t.Fatal(v, err)
	}
	legacy := `{"tenant_name":"legacy","workflows":["first"],"tools":["extra"],"workflow_tools":["w"],"mcp_tools":["m"],"export_all_workflows":true}`
	old, err := ParseSelection([]byte(legacy))
	if err != nil || !old.References || old.Secrets || !old.Apps.All || old.Source.Name != "legacy" || !slices.Equal(old.Apps.IDs, []string{"first"}) ||
		!reflect.DeepEqual(old.Additional, Tools{[]string{"extra"}, []string{"w"}, []string{"m"}}) || old.Import != tpl.Import {
		t.Fatal(old, err)
	}
	raw = []byte(legacy[:len(legacy)-1] + `,"source_tenant":{"name":"new"},"apps":{"ids":[],"all":false},"additional_tools":{"api_tools":[]},"include_referenced_tools":false,"import_options":{"id_strategy":"generate-new-id","conflict_strategy":"skip","create_app_api_token_on_import":true}}`)
	v, err = ParseSelection(raw)
	if err != nil || v.Source.Name != "new" || v.Apps.All || len(v.Apps.IDs) != 0 || v.References || len(v.Additional.API) != 0 || v.Import != (Options{true, "generate-new-id", "skip"}) {
		t.Fatal(v, err)
	}
	for _, bad := range []string{`null`, `{}`, `[]`, `{"source_tenant":{"id":"x"}}`, `{"source_tenant":{"mode":"many","name":"x"}}`, `{"tenant_name":"x","apps":{"modes":["chat"]}}`, `{"tenant_name":"x","import_options":{"id_strategy":"bad"}}`, `{"tenant_name":"x","import_options":{"conflict_strategy":"bad"}}`, `{"tenant_name":"x","include_secrets":"false"}`} {
		if _, err := ParseSelection([]byte(bad)); err == nil {
			t.Error(bad)
		}
	}
}
