package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Serialize rotations by subject and device, including approvals for
// different user codes. The release uses this same digest in Redis.
func (c *Console) withDeviceApproval(ctx context.Context, state *domain.DeviceState, email, issuer string, fn func(string) error) error {
	guard := domain.OAuthDigest(strings.Join([]string{email, issuer, state.Client, state.Label}, "\x00"))
	owner := deviceRandom(16)
	acquired, err := c.Sessions.ClaimDeviceApproval(ctx, guard, owner, time.Minute)
	if err != nil {
		return err
	}
	if !acquired {
		return domain.ErrDeviceInProgress
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := c.Sessions.ReleaseDeviceApproval(cleanup, guard, owner); err != nil {
			slog.WarnContext(ctx, "device approval guard release failed")
		}
	}()
	current, err := c.Sessions.LookupDevice(ctx, state.UserCode)
	if err != nil {
		return err
	}
	if current == nil || current.Code != state.Code || current.Client != state.Client || current.Label != state.Label {
		return domain.ErrDeviceStateLost
	}
	if current.Status != domain.DevicePending {
		return domain.ErrDeviceResolved
	}
	return fn(owner)
}

func (c *Console) issueDevice(ctx context.Context, state *domain.DeviceState, owner string, payload *domain.DevicePayload) error {
	ttl := c.Config.OAuthDeviceTTL
	if ttl <= 0 {
		ttl = 14 * 24 * time.Hour
	}
	token := domain.DeviceToken{Client: state.Client, Label: state.Label, Expires: time.Now().UTC().Add(ttl)}
	if a := payload.Account; a != nil {
		token.Prefix, token.Account, token.Email, token.Issuer = "dfoa_", a.ID, a.Email, "dify:account"
	} else {
		if strings.TrimSpace(payload.Issuer) == "" || payload.Email == "" {
			return domain.ErrDeviceStateLost
		}
		token.Prefix, token.Email, token.Issuer = "dfoe_", payload.Email, payload.Issuer
	}
	payload.Token = token.Prefix + deviceRandom(32)
	payload.Expires = token.Expires.Format("2006-01-02T15:04:05.000000-07:00")
	token.Digest = domain.OAuthDigest(payload.Token)
	rotation, err := c.Accounts.RotateDeviceToken(ctx, token)
	if err != nil {
		return err
	}
	payload.TokenID = rotation.ID
	previous := ""
	if rotation.Previous != nil {
		previous = rotation.Previous.Digest
	}
	if previous != "" {
		if err = c.Sessions.InvalidateOAuth(ctx, previous); err != nil {
			c.undoDevice(ctx, rotation, previous)
			return err
		}
	}
	err = c.Sessions.ResolveDevice(ctx, state.Code, owner, payload)
	if err == nil {
		return nil
	}
	if !errors.Is(err, domain.ErrDeviceStateLost) {
		// The Redis reply might be lost after SETEX. If the state has already
		// been consumed or cannot be read, do not revoke a possibly delivered token.
		confirm, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		current, readErr := c.Sessions.LoadDevice(confirm, state.Code)
		if readErr != nil || current == nil {
			return domain.ErrDeviceUncertain
		}
		if current.Status == domain.DeviceApproved && current.Marker != nil && *current.Marker == domain.DeviceMarker(owner, rotation.ID) {
			return nil
		}
	}
	c.undoDevice(ctx, rotation, previous)
	return err
}

func (c *Console) undoDevice(ctx context.Context, rotation domain.DeviceRotation, previous string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	changed, err := c.Accounts.UndoDeviceToken(cleanup, rotation)
	if err != nil {
		slog.ErrorContext(ctx, "device token rollback failed", "token_id", rotation.ID)
		return
	}
	if changed {
		if err := c.Sessions.InvalidateOAuth(cleanup, rotation.Digest, previous); err != nil {
			slog.WarnContext(ctx, "device cache invalidation failed", "token_id", rotation.ID)
		}
	}
}
