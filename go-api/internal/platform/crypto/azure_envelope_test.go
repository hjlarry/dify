package crypto

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	azfake "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys/fake"
	"github.com/google/uuid"
)

// Use the same version-tagged test values as the original Python
// FakeCryptographyClient. No Azure credentials or network calls are used.
type versionedVault struct {
	tenant, current, disabled string
	wraps, unwraps            []string
}

func (f *versionedVault) keys(t *testing.T) CredentialKeys {
	t.Helper()
	server := fake.Server{
		NewListKeyPropertiesVersionsPager: func(name string, _ *azkeys.ListKeyPropertiesVersionsOptions) (p azfake.PagerResponder[azkeys.ListKeyPropertiesVersionsResponse]) {
			if name != "dify-tenant-"+f.tenant {
				t.Error("wrong tenant name")
			}
			page := func(version string, second int) {
				row := &azkeys.KeyProperties{KID: vaultID(name, version), Attributes: &azkeys.KeyAttributes{Created: to.Ptr(time.Date(2025, 1, 1, 0, 0, second, 0, time.UTC))}}
				p.AddPage(200, azkeys.ListKeyPropertiesVersionsResponse{KeyPropertiesListResult: azkeys.KeyPropertiesListResult{Value: []*azkeys.KeyProperties{row}}}, nil)
			}
			page("old", 1)
			page(f.current, 3)
			page("middle", 2)
			return
		},
		WrapKey: func(_ context.Context, name, ver string, p azkeys.KeyOperationParameters, _ *azkeys.WrapKeyOptions) (r azfake.Responder[azkeys.WrapKeyResponse], e azfake.ErrorResponder) {
			// The SDK fake's parameter regexp includes '/', so split
			// the captured version if the matcher included it in name.
			if ver == "" {
				name, ver, _ = strings.Cut(name, "/")
			}
			if name != "dify-tenant-"+f.tenant || ver != f.current || p.Algorithm == nil || *p.Algorithm != "RSA-OAEP-256" || len(p.Value) != 16 {
				t.Errorf("invalid wrap name=%s ver=%s size=%d alg=%v", name, ver, len(p.Value), p.Algorithm != nil && *p.Algorithm == "RSA-OAEP-256")
			}
			f.wraps = append(f.wraps, ver)
			r.SetResponse(200, azkeys.WrapKeyResponse{KeyOperationResult: azkeys.KeyOperationResult{Result: append([]byte(ver+":"), p.Value...)}}, nil)
			return
		},
		UnwrapKey: func(_ context.Context, name, ver string, p azkeys.KeyOperationParameters, _ *azkeys.UnwrapKeyOptions) (r azfake.Responder[azkeys.UnwrapKeyResponse], e azfake.ErrorResponder) {
			if ver == "" {
				name, ver, _ = strings.Cut(name, "/")
			}
			f.unwraps = append(f.unwraps, ver)
			if name != "dify-tenant-"+f.tenant || p.Algorithm == nil || *p.Algorithm != "RSA-OAEP-256" || ver == f.disabled || !bytes.HasPrefix(p.Value, []byte(ver+":")) {
				e.SetResponseError(403, "KeyUnavailable")
				return
			}
			r.SetResponse(200, azkeys.UnwrapKeyResponse{KeyOperationResult: azkeys.KeyOperationResult{Result: p.Value[len(ver)+1:]}}, nil)
			return
		},
	}
	return CredentialKeys{Vault: testVault(t, &server)}
}

func TestAzureEnvelopeRotation(t *testing.T) {
	f := &versionedVault{tenant: uuid.NewString(), current: "v1"}
	keys := f.keys(t)
	ref := "dify-tenant-" + f.tenant
	enc, err := keys.Encryptor(t.Context(), f.tenant, ref)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := keys.Decryptor(t.Context(), f.tenant, ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = keys.Decryptor(t.Context(), uuid.NewString(), ref); err == nil {
		t.Fatal("cross-tenant reference")
	}
	before, err := enc("中文")
	if err != nil {
		t.Fatal(err)
	}
	f.current = "v2"
	after, err := enc("")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := dec(before); err != nil || s != "中文" {
		t.Fatal("old version", err)
	}
	if s, err := dec(after); err != nil || s != "" {
		t.Fatal("new version", err)
	}
	if strings.Join(f.wraps, ",") != "v1,v2" || strings.Join(f.unwraps, ",") != "v1,v2" {
		t.Fatal("version mismatch")
	}
	f.disabled = "v1"
	if _, err = dec(before); err == nil {
		t.Fatal("disabled key")
	}
	if s, err := dec(after); err != nil || s != "" {
		t.Fatal("disabled old version affected current key")
	}
	raw, err := base64.StdEncoding.DecodeString(after)
	if err != nil {
		t.Fatal(err)
	}
	count := len(f.unwraps)
	for n := 0; n < len(raw); n++ {
		if _, err = dec(base64.StdEncoding.EncodeToString(raw[:n])); err == nil {
			t.Fatal("truncated", n)
		}
	}
	if len(f.unwraps) != count {
		t.Fatal("incomplete envelope reached vault")
	}
	raw[len(raw)-1] ^= 1
	if _, err = dec(base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("modified envelope accepted")
	}
}
