package crypto

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	azfake "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys/fake"
	"github.com/google/uuid"
)

const testVaultURL = "https://test.vault.azure.net"

func testVault(t *testing.T, server *fake.Server) *AzureKeyVault {
	t.Helper()
	client, err := azkeys.NewClient(testVaultURL, &azfake.TokenCredential{}, &azkeys.ClientOptions{ClientOptions: azcore.ClientOptions{Transport: fake.NewServerTransport(server), Retry: policy.RetryOptions{MaxRetries: -1}}})
	if err != nil {
		t.Fatal(err)
	}
	return &AzureKeyVault{client: client, size: 3072, days: 28}
}

func vaultID(name, ver string) *azkeys.ID {
	return to.Ptr(azkeys.ID(testVaultURL + "/keys/" + name + "/" + ver))
}

func TestAzureKeyProvisioning(t *testing.T) {
	ctx := t.Context()
	id := uuid.NewString()
	deploy, workspace := "dify-deployment-"+id, "dify-tenant-"+id
	status := http.StatusNotFound
	created := map[string]int{}
	rotated := map[string]int{}
	props := &azkeys.KeyAttributes{}
	server := fake.Server{
		GetKey: func(_ context.Context, name, version string, _ *azkeys.GetKeyOptions) (r azfake.Responder[azkeys.GetKeyResponse], e azfake.ErrorResponder) {
			// azkeys' fake includes the trailing separator in the name for an unversioned GET.
			name = strings.TrimSuffix(name, "/")
			if name != deploy || version != "" {
				t.Errorf("wrong deployment identity %q version %q", name, version)
			}
			if status != 200 {
				e.SetResponseError(status, "Unavailable")
				return
			}
			r.SetResponse(200, azkeys.GetKeyResponse{KeyBundle: azkeys.KeyBundle{Attributes: props, Key: &azkeys.JSONWebKey{KID: vaultID(name, "v1")}}}, nil)
			return
		},
		CreateKey: func(_ context.Context, name string, p azkeys.CreateKeyParameters, _ *azkeys.CreateKeyOptions) (r azfake.Responder[azkeys.CreateKeyResponse], e azfake.ErrorResponder) {
			if p.Kty == nil || *p.Kty != azkeys.KeyTypeRSA || p.KeySize == nil || *p.KeySize != 3072 {
				t.Error("wrong key configuration")
			}
			created[name]++
			status = 200
			r.SetResponse(200, azkeys.CreateKeyResponse{KeyBundle: azkeys.KeyBundle{Key: &azkeys.JSONWebKey{KID: vaultID(name, "v1")}}}, nil)
			return
		},
		UpdateKeyRotationPolicy: func(_ context.Context, name string, p azkeys.KeyRotationPolicy, _ *azkeys.UpdateKeyRotationPolicyOptions) (r azfake.Responder[azkeys.UpdateKeyRotationPolicyResponse], e azfake.ErrorResponder) {
			if p.Attributes != nil || len(p.LifetimeActions) != 1 || *p.LifetimeActions[0].Action.Type != azkeys.KeyRotationPolicyActionRotate || *p.LifetimeActions[0].Trigger.TimeAfterCreate != "P28D" {
				t.Error("rotation must preserve old versions")
			}
			rotated[name]++
			r.SetResponse(200, azkeys.UpdateKeyRotationPolicyResponse{}, nil)
			return
		},
	}
	keys := CredentialKeys{Vault: testVault(t, &server), Root: t.TempDir()}
	if _, err := keys.ProvisionDeployment(ctx, id, &deploy); err == nil {
		t.Fatal("missing key unexpectedly replaced")
	}
	status = 403
	if _, err := keys.ProvisionDeployment(ctx, id, nil); err == nil {
		t.Fatal("denied read treated as missing")
	}
	status = 404
	for _, previous := range []*string{nil, nil, &deploy} {
		if got, err := keys.ProvisionDeployment(ctx, id, previous); err != nil || got != deploy {
			t.Fatal("initialize", got, err)
		}
	}
	if _, err := keys.ProvisionDeployment(ctx, id, &workspace); err == nil {
		t.Fatal("accepted wrong reference")
	}
	for _, p := range []*azkeys.KeyAttributes{{Enabled: to.Ptr(false)}, {Expires: to.Ptr(time.Now().Add(-time.Hour))}, {NotBefore: to.Ptr(time.Now().Add(time.Hour))}} {
		props = p
		if _, err := keys.ProvisionDeployment(ctx, id, &deploy); err == nil {
			t.Fatal("accepted unavailable deployment key")
		}
	}
	if got, err := keys.Create(ctx, id, false); err != nil || got != workspace {
		t.Fatal(got, err)
	}
	if err := keys.DiscardUncommitted(id, workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Load(ctx, id, false, workspace); err == nil {
		t.Fatal("read a vault key from disk")
	}
	if created[deploy] != 1 || created[workspace] != 1 || rotated[deploy] != 3 || rotated[workspace] != 1 {
		t.Fatal(created, rotated)
	}
}

func TestAzureKeyConfig(t *testing.T) {
	t.Setenv("KEY_PROVIDER_TYPE", "local")
	if v, err := OpenKeyVault(); v != nil || err != nil {
		t.Fatal("unexpected vault")
	}
	t.Setenv("KEY_PROVIDER_TYPE", "azure-keyvault")
	t.Setenv("AZURE_KEYVAULT_VAULT_URL", testVaultURL)
	t.Setenv("AZURE_KEYVAULT_KEY_SIZE", "2048")
	t.Setenv("AZURE_KEYVAULT_ROTATION_INTERVAL_DAYS", "")
	for k, bad := range map[string]string{"KEY_PROVIDER_TYPE": "other", "AZURE_KEYVAULT_VAULT_URL": "http://invalid", "AZURE_KEYVAULT_KEY_SIZE": "123", "AZURE_KEYVAULT_ROTATION_INTERVAL_DAYS": "6"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, bad)
			if _, err := OpenKeyVault(); err == nil {
				t.Fatal("accepted invalid key configuration")
			}
		})
	}
}
