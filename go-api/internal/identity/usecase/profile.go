package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"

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
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
			p.AvatarURL = &ref
		} else if uuid.Validate(ref) == nil {
			ok, err := c.Accounts.OwnAvatar(ctx, s, ref)
			if err != nil {
				return p, err
			}
			if ok {
				u := strings.TrimRight(c.Config.ConsoleAPIURL, "/") + "/console/api/accounts/" + p.ID + "/avatars/" + ref
				p.AvatarURL = &u
			}
		}
	}
	return p, nil
}
