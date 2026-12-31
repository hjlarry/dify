package crypto

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
)

// StageWorkspaceKey is used only by the offline reset command, under the
// database reset lock. Do not overwrite the live key before SQL commits.
func (k CredentialKeys) StageWorkspaceKey(ctx context.Context, tenant string) (string, error) {
	if k.Vault != nil {
		return k.Create(ctx, tenant, false)
	}
	path, err := pathFor(tenant, false)
	if err != nil {
		return "", err
	}
	ref, material, err := generatePair(ctx)
	if err != nil {
		return "", err
	}
	pending := path + ".pending-reset"
	objects := k.objects()
	if err = objects.Replace(ctx, pending, material); err != nil {
		return "", err
	}
	stored, err := objects.Read(ctx, pending, 64<<10)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(stored, material) {
		return "", ErrInvalidPEM
	}
	return ref, nil
}

// FinishWorkspaceKey publishes only a staged key matching the committed
// reference. An interrupted run can finish without purging providers twice.
func (k CredentialKeys) FinishWorkspaceKey(ctx context.Context, tenant, reference string) (bool, error) {
	if k.Vault != nil {
		return false, nil
	}
	path, err := pathFor(tenant, false)
	if err != nil {
		return false, err
	}
	objects := k.objects()
	pending := path + ".pending-reset"
	data, err := objects.Read(ctx, pending, 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	key, err := ParseRSAPrivateKeyPEM(data)
	if err != nil {
		return false, err
	}
	actual, err := publicReference(key)
	if err != nil || actual != reference {
		return false, err
	}
	if err = objects.Replace(ctx, path, data); err != nil {
		return false, err
	}
	published, err := objects.Read(ctx, path, 64<<10)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(published, data) {
		return false, ErrInvalidPEM
	}
	if k.Cache != nil {
		if err = k.Cache.Del(ctx, k.cacheKey(path)).Err(); err != nil {
			return false, err
		}
	}
	return true, objects.Remove(ctx, pending)
}
