package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func (c *Console) ChangePassword(ctx context.Context, id, current, next string) error {
	old, err := c.Accounts.Credentials(ctx, id)
	if err != nil {
		return err
	}
	if old.Digest != "" {
		ok, err := crypto.VerifyPassword(current, old.Digest, old.Salt, c.Config.PasswordPepper)
		if !ok || err != nil {
			return domain.Reject(400, "current_password_incorrect", "Current password is incorrect.")
		}
	}
	digest, salt, err := c.newPassword(next)
	if err != nil {
		return err
	}
	return c.Accounts.ChangePassword(ctx, id, old.Digest, digest, salt)
}

func (c *Console) newPassword(password string) (string, string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", "", err
	}
	digest, err := crypto.HashPassword(password, salt, c.Config.PasswordPepper)
	if err != nil {
		return "", "", err
	}
	return digest, base64.StdEncoding.EncodeToString(salt), nil
}

func (c *Console) ReadProfile(ctx context.Context, s domain.ConsoleSubject, full bool) (domain.AccountProfile, error) {
	p, err := c.Accounts.Profile(ctx, s.AccountID)
	if err != nil {
		return p, err
	}
	if !full {
		p.HasTenant, p.HasOwnedTenant = nil, nil
	}
	if p.Avatar != nil {
		ref := *p.Avatar
		if domain.ExternalAvatar(ref) {
			p.AvatarURL = &ref
		} else if id, parseErr := uuid.Parse(ref); parseErr == nil {
			_, err := c.Accounts.AvatarTenant(ctx, p.ID, id.String(), true)
			if err == nil {
				u := strings.TrimRight(c.Config.ConsoleAPIURL, "/") + "/console/api/accounts/" + p.ID + "/avatars/" + id.String()
				p.AvatarURL = &u
			} else if !errors.Is(err, domain.ErrAvatarNotFound) {
				return p, err
			}
		}
		if p.AvatarURL == nil {
			p.Avatar = nil
		}
	}
	return p, nil
}

func (c *Console) ResolveAvatar(ctx context.Context, owner, avatar string) (string, error) {
	if domain.ExternalAvatar(avatar) {
		return avatar, nil
	}
	id, err := uuid.Parse(avatar)
	if err != nil {
		return "", domain.ErrAvatarNotFound
	}
	if _, err = c.Accounts.AvatarTenant(ctx, owner, id.String(), false); err != nil {
		return "", err
	}
	uri, err := (crypto.Preview{Secret: c.Config.SecretKey}).URI("file", id.String(), false, time.Now())
	if err != nil {
		return "", err
	}
	return strings.TrimRight(cmp.Or(c.Config.FilesURL, c.Config.ConsoleAPIURL), "/") + uri, nil
}

// Assigned avatars are visible to signed-in Console accounts even before
// workspace activation. Ownership and the current pointer precede cache hits.
func (c *Console) AssignedAvatar(ctx context.Context, access, owner, file string) (string, error) {
	if _, err := c.sessionAccount(ctx, access, "", "", false); err != nil {
		return "", err
	}
	return c.Accounts.AvatarTenant(ctx, owner, file, true)
}
