package crypto

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/google/uuid"
)

const vaultEnvelopeVersion byte = 1
const vaultAlgorithm = azkeys.EncryptionAlgorithmRSAOAEP256

type vaultMetadata struct {
	Version   string                     `json:"key_version"`
	Algorithm azkeys.EncryptionAlgorithm `json:"wrap_alg"`
}

var vaultVersion = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// Resolve each new data key against the latest version across all pages.
// Unwrapping uses the version recorded by the writer, even after rotation.
func (v *AzureKeyVault) latest(ctx context.Context, name string) (string, error) {
	pager := v.client.NewListKeyPropertiesVersionsPager(name, nil)
	var selected string
	var created time.Time
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return "", errVaultKey
		}
		for _, key := range page.Value {
			if key == nil || key.KID == nil || !vaultVersion.MatchString(key.KID.Version()) || key.KID.Name() != name {
				return "", errVaultKey
			}
			var date time.Time
			if a := key.Attributes; a != nil && a.Created != nil {
				date = *a.Created
			}
			if selected == "" || date.After(created) {
				selected, created = key.KID.Version(), date
			}
		}
	}
	if selected == "" {
		return "", errVaultKey
	}
	return selected, nil
}

func (v *AzureKeyVault) encrypt(ctx context.Context, name, plain string) (string, error) {
	version, err := v.latest(ctx, name)
	if err != nil {
		return "", err
	}
	key, nonce := make([]byte, 16), make([]byte, 16)
	if _, err = rand.Read(key); err != nil {
		return "", err
	}
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	ciphertext, tag, err := EncryptEAX(key, nonce, []byte(plain), nil)
	if err != nil {
		return "", err
	}
	wrapped, err := v.client.WrapKey(ctx, name, version, azkeys.KeyOperationParameters{Algorithm: to.Ptr(vaultAlgorithm), Value: key}, nil)
	if err != nil || len(wrapped.Result) == 0 || len(wrapped.Result) > 65535 {
		return "", errVaultKey
	}
	meta, err := json.Marshal(vaultMetadata{version, vaultAlgorithm})
	if err != nil {
		return "", err
	}
	raw := append(bytes.Clone(hybridPrefix), vaultEnvelopeVersion)
	raw = binary.BigEndian.AppendUint16(raw, uint16(len(meta)))
	raw = append(raw, meta...)
	raw = binary.BigEndian.AppendUint16(raw, uint16(len(wrapped.Result)))
	raw = append(raw, wrapped.Result...)
	raw = append(raw, nonce...)
	raw = append(raw, tag...)
	raw = append(raw, ciphertext...)
	return base64.StdEncoding.EncodeToString(raw), nil
}

func (v *AzureKeyVault) decrypt(ctx context.Context, name, encoded string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !bytes.HasPrefix(raw, hybridPrefix) {
		return "", ErrInvalidPayload
	}
	b := raw[len(hybridPrefix):]
	if len(b) < 3 || b[0] != vaultEnvelopeVersion {
		return "", ErrInvalidPayload
	}
	n := int(binary.BigEndian.Uint16(b[1:]))
	b = b[3:]
	var meta vaultMetadata
	if len(b) < n+2 || json.Unmarshal(b[:n], &meta) != nil || meta.Algorithm != "" && meta.Algorithm != vaultAlgorithm {
		return "", ErrInvalidPayload
	}
	size := int(binary.BigEndian.Uint16(b[n:]))
	b = b[n+2:]
	if size == 0 || len(b) < size+32 {
		return "", ErrInvalidPayload
	}
	if meta.Version == "" {
		// Original reads allow metadata created before pinning was added.
		meta.Version, err = v.latest(ctx, name)
		if err != nil {
			return "", err
		}
	}
	if !vaultVersion.MatchString(meta.Version) {
		return "", ErrInvalidPayload
	}
	key, err := v.client.UnwrapKey(ctx, name, meta.Version, azkeys.KeyOperationParameters{Algorithm: to.Ptr(vaultAlgorithm), Value: b[:size]}, nil)
	if err != nil || len(key.Result) != 16 {
		return "", errVaultKey
	}
	b = b[size:]
	plain, err := DecryptEAX(key.Result, b[:16], b[32:], b[16:32], nil)
	if err != nil || !utf8.Valid(plain) {
		return "", ErrInvalidPayload
	}
	return string(plain), nil
}

func (k CredentialKeys) Encryptor(ctx context.Context, tenant, reference string) (func(string) (string, error), error) {
	if k.Vault != nil {
		if uuid.Validate(tenant) != nil || reference != "dify-tenant-"+tenant {
			return nil, errVaultKey
		}
		return func(plain string) (string, error) { return k.Vault.encrypt(ctx, reference, plain) }, nil
	}
	public, err := ParseRSAPublicKeyPEM([]byte(reference))
	if err != nil {
		return nil, err
	}
	return func(plain string) (string, error) { return EncryptTokenHybrid(plain, public) }, nil
}

func (k CredentialKeys) Decryptor(ctx context.Context, tenant, reference string) (func(string) (string, error), error) {
	if k.Vault != nil {
		if uuid.Validate(tenant) != nil || reference != "dify-tenant-"+tenant {
			return nil, errVaultKey
		}
		return func(encoded string) (string, error) { return k.Vault.decrypt(ctx, reference, encoded) }, nil
	}
	key, err := k.Load(ctx, tenant, false, reference)
	if err != nil {
		return nil, err
	}
	return func(encoded string) (string, error) { return DecryptToken(encoded, key) }, nil
}
