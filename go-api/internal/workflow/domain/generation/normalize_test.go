package generation

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestGraphNormalization(t *testing.T) {
	var g Graph
	const raw = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[
 {"variable":"f","type":"file","allowed_file_types":["custom","audio"]},{"variable":"empty","type":"select","options":[1,null,"  "]},
 {"variable":"ok","type":"select","options":["A",""," B "]}
 ]}},
 {"id":"d","data":{"type":"document-extractor","variable_selector":["s","docs"],"is_array_file":true}},
 {"id":"b","data":{"type":"if-else","cases":[{"case_id":"yes","conditions":[
 {"variable_selector":["s","docs"],"comparison_operator":"in","value":5},
 {"variable_selector":["h","status_code"],"comparison_operator":">=","value":200.0},
 {"variable_selector":["s","ok"],"varType":"custom","value":[true,12,null]}
 ]}]}},
 {"id":"h","data":{"type":"http-request","authorization":{},"body":{"type":"none","data":[{"value":"bad"}]}}},
 {"id":"p","data":{"type":"parameter-extractor","query":[["s","ok"]]}}
 ],"edges":[]}`
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatal(err)
	}
	g.Normalize("workflow")
	vars := objects(obj(g.Nodes[0]["data"])["variables"])
	if len(vars) != 4 || !reflect.DeepEqual(vars[0]["allowed_file_types"], []any{"audio"}) || vars[1]["type"] != "text-input" || !reflect.DeepEqual(vars[2]["options"], []any{"A", " B "}) || vars[3]["type"] != "file-list" || !reflect.DeepEqual(vars[3]["allowed_file_types"], []any{"document"}) {
		t.Fatal(vars)
	}
	conds := objects(objects(obj(g.Nodes[2]["data"])["cases"])[0]["conditions"])
	if conds[0]["varType"] != "array[file]" || !reflect.DeepEqual(conds[0]["value"], []any{"5"}) || conds[1]["varType"] != "number" || conds[1]["comparison_operator"] != "≥" || conds[1]["value"] != "200" || conds[2]["varType"] != "custom" || !reflect.DeepEqual(conds[2]["value"], []any{"True", "12", "None"}) {
		t.Fatal(conds)
	}
	h := obj(g.Nodes[3]["data"])
	if obj(h["authorization"])["type"] != "no-auth" || len(objects(obj(h["body"])["data"])) != 0 || !reflect.DeepEqual(obj(g.Nodes[4]["data"])["query"], []any{"s", "ok"}) {
		t.Fatal(h, g.Nodes[4])
	}
}
