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
	"github.com/redis/go-redis/v9"
)

// LocalKeys follows the on-disk paths used by libs/rsa.py and
// libs/key_providers/deployment_local.py.
type LocalKeys struct {
	Root   string
	Cache  *redis.Client
	Prefix string
}

func pathFor(id string, deployment bool) (string, error) {
	if uuid.Validate(id) != nil {
		return "", errors.New("invalid key owner ID")
	}
	prefix := "privkeys"
	if deployment {
		prefix = "privkeys/deployments"
	}
	return filepath.Join(prefix, id, "private.pem"), nil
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
	public, err := x509.MarshalPKIXPublicKey(&private.PublicKey)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(k.Root, 0700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(k.Root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	err = pem.Encode(file, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)})
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(path)
		return "", err
	}
	return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))), nil
}

// DiscardUncommitted removes a freshly created workspace key only after
// PostgreSQL has definitively rejected or rolled back its transaction.
func (k LocalKeys) DiscardUncommitted(id, public string) error {
	path, err := pathFor(id, false)
	if err != nil {
		return err
	}
	if _, err = (LocalKeys{Root: k.Root}).Load(context.Background(), id, false, public); err != nil {
		return err
	}
	root, err := os.OpenRoot(k.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Remove(path); err != nil {
		return err
	}
	_ = root.Remove(filepath.Dir(path))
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
	root, err := os.OpenRoot(k.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile(path)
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
