package domain

import (
	"reflect"
	"testing"
)

func TestDatasourceCredentialValidation(t *testing.T) {
	plugin := Datasource{Declaration: Object{"provider_type": "online_drive", "datasources": []any{Object{"identity": Object{"name": "files"}}}, "credentials_schema": []any{
		Object{"name": "key", "required": true, "type": "secret-input"},
		Object{"name": "region", "type": "select", "options": []any{Object{"value": "us"}}, "default": "us"},
		Object{"name": "version", "type": "text-input", "default": 2},
	}}}
	if !plugin.Declares("online_drive", "files") || plugin.Declares("online_document", "files") || plugin.Declares("online_drive", "other") {
		t.Fatal("declaration mismatch")
	}
	for _, c := range []Credentials{{}, {"key": 1}, {"key": "a", "unknown": "b"}, {"key": "a", "region": "bad"}, {"key": "a", "version": 1}} {
		if _, err := plugin.ValidationCredentials(c); err == nil {
			t.Fatal("invalid credential accepted")
		}
	}
	in := Credentials{"key": "secret"}
	if got, err := plugin.ValidationCredentials(in); err != nil || !reflect.DeepEqual(got, Credentials{"key": "secret", "region": "us", "version": "2"}) || len(in) != 1 {
		t.Fatal("credential defaults", err)
	}
}
