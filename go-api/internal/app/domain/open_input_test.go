package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestOpenInputSchema(t *testing.T) {
	var graph PublishedGraph
	err := json.Unmarshal([]byte(`{"nodes":[{"data":{"type":"start","variables":[
        {"type":"text-input","label":"名称","variable":"name","max_length":7,"required":true,"default":"private"},
        {"type":"paragraph","variable":"notes","max_length":0},
        {"type":"select","variable":"lang","options":["中文","English"]},
        {"type":"number","variable":"age","required":true},
        {"type":"file","variable":"image"},
        {"type":"file-list","variable":"images","required":true},
        {"type":"future","variable":"unknown","required":true}
    ]}}]}`), &graph)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := (WebDefinition{Graph: &graph}).FeatureFields()
	if err != nil {
		t.Fatal(err)
	}
	schema := OpenInputSchema("workflow", PublicParameters(fields))
	props := schema["properties"].(View)
	inputs := props["inputs"].(View)
	if len(props) != 1 || !reflect.DeepEqual(schema["required"], []string{"inputs"}) || inputs["additionalProperties"] != false ||
		!reflect.DeepEqual(inputs["required"], []string{"name", "age", "images"}) {
		t.Fatal(schema)
	}
	row := inputs["properties"].(View)
	if len(row) != 6 || !reflect.DeepEqual(row["name"], View{"title": "名称", "type": "string", "maxLength": 7}) ||
		!reflect.DeepEqual(row["notes"], View{"title": "notes", "type": "string"}) || row["age"].(View)["type"] != "number" ||
		!reflect.DeepEqual(row["lang"].(View)["enum"], []any{"中文", "English"}) {
		t.Fatal(row)
	}
	list := row["images"].(View)
	file := list["items"].(View)
	if list["type"] != "array" || file["additionalProperties"] != true || len(file["properties"].(View)) != 4 ||
		!reflect.DeepEqual(file["properties"], row["image"].(View)["properties"]) {
		t.Fatal(row)
	}
}

func TestOpenInputSchemaPublicationAndLegacyForms(t *testing.T) {
	d := WebDefinition{Model: []byte(`{"user_input_form":"[{\"select\":{\"variable\":\"item\"}},{\"a\":{},\"b\":{}},null,{\"file\":123},{\"text-input\":{}},{}]"}`)}
	fields, err := d.FeatureFields()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"chat", "agent-chat", "advanced-chat"} {
		schema := OpenInputSchema(mode, PublicParameters(fields))
		props := schema["properties"].(View)
		items := props["inputs"].(View)["properties"].(View)
		if !reflect.DeepEqual(schema["required"], []string{"query", "inputs"}) || props["query"].(View)["minLength"] != 1 ||
			len(items) != 1 || !reflect.DeepEqual(items["item"].(View)["enum"], []any{}) {
			t.Fatal(schema)
		}
	}
	empty := OpenInputSchema("chat", nil)
	if len(empty["properties"].(View)) != 0 || !reflect.DeepEqual(empty["required"], []string{}) {
		t.Fatal(empty)
	}
	if len(OpenInputSchema("workflow", View{})["properties"].(View)) != 1 {
		t.Fatal("published form missing")
	}
}
