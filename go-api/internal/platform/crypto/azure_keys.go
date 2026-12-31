package crypto

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var errVaultKey = errtext.New("Azure Key Vault key unavailable")

// AzureKeyVault retains a logical key name in PostgreSQL. Private key
// material stays in the configured vault, including across rotations.
type AzureKeyVault struct {
	client *azkeys.Client
	size   int32
	days   int
}

func OpenKeyVault() (*AzureKeyVault, error) {
	switch os.Getenv("KEY_PROVIDER_TYPE") {
	case "", "local":
		return nil, nil
	case "azure-keyvault":
	default:
		return nil, errors.New("unsupported key provider")
	}
	raw := strings.TrimRight(os.Getenv("AZURE_KEYVAULT_VAULT_URL"), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid AZURE_KEYVAULT_VAULT_URL")
	}
	size := 2048
	if s := os.Getenv("AZURE_KEYVAULT_KEY_SIZE"); s != "" {
		size, err = strconv.Atoi(s)
		if err != nil || size != 2048 && size != 3072 && size != 4096 {
			return nil, errors.New("invalid AZURE_KEYVAULT_KEY_SIZE")
		}
	}
	days := 0
	if s := strings.TrimSpace(os.Getenv("AZURE_KEYVAULT_ROTATION_INTERVAL_DAYS")); s != "" {
		days, err = strconv.Atoi(s)
		if err != nil || days < 7 {
			return nil, errors.New("invalid AZURE_KEYVAULT_ROTATION_INTERVAL_DAYS")
		}
	}
	credential, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, errVaultKey
	}
	client, err := azkeys.NewClient(raw, credential, nil)
	if err != nil {
		return nil, errVaultKey
	}
	return &AzureKeyVault{client: client, size: int32(size), days: days}, nil
}

func (v *AzureKeyVault) create(ctx context.Context, name string) error {
	_, err := v.client.CreateKey(ctx, name, azkeys.CreateKeyParameters{Kty: to.Ptr(azkeys.KeyTypeRSA), KeySize: &v.size}, nil)
	if err != nil {
		return errVaultKey
	}
	return nil
}

func (v *AzureKeyVault) setRotation(ctx context.Context, name string) error {
	if v.days == 0 {
		return nil
	}
	// Do not expire earlier versions. Credentials pin the wrapping version.
	_, err := v.client.UpdateKeyRotationPolicy(ctx, name, azkeys.KeyRotationPolicy{
		LifetimeActions: []*azkeys.LifetimeAction{{
			Action:  &azkeys.LifetimeActionType{Type: to.Ptr(azkeys.KeyRotationPolicyActionRotate)},
			Trigger: &azkeys.LifetimeActionTrigger{TimeAfterCreate: to.Ptr(fmt.Sprintf("P%dD", v.days))},
		}},
	}, nil)
	if err != nil {
		return errVaultKey
	}
	return nil
}

func (v *AzureKeyVault) createTenant(ctx context.Context, id string) (string, error) {
	name := "dify-tenant-" + id
	if err := v.create(ctx, name); err != nil {
		return "", err
	}
	if err := v.setRotation(ctx, name); err != nil {
		return "", err
	}
	return name, nil
}

func (v *AzureKeyVault) provisionDeployment(ctx context.Context, id string, reference *string) (string, error) {
	name := "dify-deployment-" + id
	if reference != nil && *reference != name {
		return "", errVaultKey
	}
	current, err := v.client.GetKey(ctx, name, "", nil)
	var service *azcore.ResponseError
	if reference == nil && errors.As(err, &service) && service.StatusCode == http.StatusNotFound {
		if err = v.create(ctx, name); err != nil {
			return "", err
		}
		current, err = v.client.GetKey(ctx, name, "", nil)
	}
	if err != nil || current.Key == nil || current.Key.KID == nil || current.Key.KID.Version() == "" || current.Key.KID.Name() != name {
		return "", errVaultKey
	}
	if p := current.Attributes; p != nil {
		now := time.Now()
		if p.Enabled != nil && !*p.Enabled || p.Expires != nil && !now.Before(*p.Expires) || p.NotBefore != nil && now.Before(*p.NotBefore) {
			return "", errVaultKey
		}
	}
	if err = v.setRotation(ctx, name); err != nil {
		return "", err
	}
	return name, nil
}
