package usecase

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestPersonalDocumentEncryption(t *testing.T) {
	vault := &countingVault{}
	svc := Service{Personal: &providers.Service{Vault: vault}}
	expected := provider.Credentials{"key": "test", "region": "中国", "id": json.Number("9007199254740993"), "scope": []any{"a", "b"}}
	raw, err := svc.sealConnection(t.Context(), "tenant", expected)
	if err != nil || vault.writes != 1 {
		t.Fatal("encrypt complete document", err)
	}
	got, err := svc.openConnection(t.Context(), "tenant", raw)
	if err != nil || !reflect.DeepEqual(expected, got) {
		t.Fatal(err, got)
	}
	for _, bad := range []string{"", raw, "other:null", "other:[]", "other:{}{}", "other:\"legacy\""} {
		if _, err = svc.openConnection(t.Context(), "other", bad); !errors.Is(err, connection.ErrSecret) {
			t.Fatal("accepted non-object or cross-tenant credential", err)
		}
	}
}
