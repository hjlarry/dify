package crypto

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha3"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/redis/go-redis/v9"
)

// LocalKeys follows the on-disk paths used by libs/rsa.py and
// libs/key_providers/deployment_local.py.
type LocalKeys struct {
	Root    string
	Objects blob.Store
	Cache   *redis.Client
	Prefix  string
}

func (k LocalKeys) objects() blob.Store {
	if k.Objects == nil {
		return blob.Local{Root: k.Root, SyncBeforePublish: true}
	}
	if local, ok := k.Objects.(blob.Local); ok {
		local.SyncBeforePublish = true
		return local
	}
	return k.Objects
}

func pathFor(id string, deployment bool) (string, error) {
	if uuid.Validate(id) != nil {
		return "", errors.New("invalid key owner ID")
	}
	prefix := "privkeys"
	if deployment {
		prefix = "privkeys/deployments"
	}
	return filepath.ToSlash(filepath.Join(prefix, id, "private.pem")), nil
}

func (k LocalKeys) Create(ctx context.Context, id string, deployment bool) (string, error) {
	path, err := pathFor(id, deployment)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	public, err := publicReference(private)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)})
	if err = k.objects().Create(ctx, path, data); err != nil {
		return "", err
	}
	return public, nil
}

func publicReference(key *rsa.PrivateKey) (string, error) {
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))), nil
}

// ProvisionDeployment is an explicit operator action. If a previous attempt
// published private material but failed to commit, reuse that material.
// A committed reference may never authorize creation of a replacement.
func (k LocalKeys) ProvisionDeployment(ctx context.Context, id string, reference *string) (string, error) {
	path, err := pathFor(id, true)
	if err != nil {
		return "", err
	}
	objects := k.objects()
	data, err := objects.Read(ctx, path, 64<<10)
	if errors.Is(err, os.ErrNotExist) && reference == nil {
		ref, createErr := k.Create(ctx, id, true)
		if !errors.Is(createErr, os.ErrExist) {
			return ref, createErr
		}
		data, err = objects.Read(ctx, path, 64<<10)
	}
	if err != nil {
		return "", err
	}
	private, err := ParseRSAPrivateKeyPEM(data)
	if err != nil {
		return "", err
	}
	actual, err := publicReference(private)
	if err != nil {
		return "", err
	}
	if reference != nil && actual != *reference {
		return "", ErrInvalidPEM
	}
	return actual, nil
}

// DiscardUncommitted removes a freshly created workspace key only after
// PostgreSQL has definitively rejected or rolled back its transaction.
func (k LocalKeys) DiscardUncommitted(id, public string) error {
	path, err := pathFor(id, false)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	k.Cache = nil
	if _, err = k.Load(ctx, id, false, public); err != nil {
		return err
	}
	objects := k.objects()
	if err = objects.Remove(ctx, path); err != nil {
		return err
	}
	if local, ok := objects.(blob.Local); ok {
		if root, openErr := os.OpenRoot(local.Root); openErr == nil {
			defer root.Close()
			_ = root.Remove(filepath.Dir(path))
		}
	}
	return nil
}

func (k LocalKeys) Load(ctx context.Context, id string, deployment bool, reference string) (*rsa.PrivateKey, error) {
	path, err := pathFor(id, deployment)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	public, err := ParseRSAPublicKeyPEM([]byte(reference))
	if err != nil {
		return nil, ErrInvalidPEM
	}
	// Match libs/rsa.py's short-lived tenant cache. Check the public half on
	// every hit so a key rotation or a stale entry cannot cross workspaces.
	cacheKey := ""
	if k.Cache != nil && !deployment {
		cacheKey = fmt.Sprintf("tenant_privkey:%x", sha3.Sum256([]byte(path)))
		if k.Prefix != "" {
			cacheKey = k.Prefix + ":" + cacheKey
		}
		if data, err := k.Cache.Get(ctx, cacheKey).Bytes(); err == nil {
			if key, err := ParseRSAPrivateKeyPEM(data); err == nil && key.PublicKey.Equal(public) {
				return key, nil
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	data, err := k.objects().Read(ctx, path, 64<<10)
	if err != nil {
		return nil, err
	}
	key, err := ParseRSAPrivateKeyPEM(data)
	if err != nil {
		return nil, err
	}
	if !key.PublicKey.Equal(public) {
		return nil, ErrInvalidPEM
	}
	if cacheKey != "" {
		_ = k.Cache.Set(ctx, cacheKey, data, 120*time.Second).Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return key, nil
}
