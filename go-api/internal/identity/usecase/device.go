package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type DeviceAuthorization struct {
	Code         string `json:"device_code"`
	UserCode     string `json:"user_code"`
	Verification string `json:"verification_uri"`
	Expires      int    `json:"expires_in"`
	Interval     int    `json:"interval"`
}
type DeviceLookup struct {
	Valid     bool    `json:"valid"`
	Remaining int     `json:"expires_in_remaining"`
	Client    *string `json:"client_id"`
}

func (c *Console) StartDevice(ctx context.Context, client, label, ip, origin string) (DeviceAuthorization, error) {
	if client == "" || !slices.Contains(strings.Split(c.Config.KnownDeviceClients, ","), client) {
		return DeviceAuthorization{}, domain.ErrDeviceClient
	}
	state, err := c.Sessions.StartDevice(ctx, client, label, ip)
	if err != nil {
		return DeviceAuthorization{}, err
	}
	base := strings.TrimRight(cmp.Or(c.Config.ConsoleWebURL, origin), "/")
	return DeviceAuthorization{Code: state.Code, UserCode: state.UserCode, Verification: base + "/device", Expires: int(domain.DeviceTTL.Seconds()), Interval: int(domain.DevicePollInterval.Seconds())}, nil
}

func (c *Console) LookupDevice(ctx context.Context, userCode string) (DeviceLookup, error) {
	state, err := c.Sessions.LookupDevice(ctx, userCode)
	if err != nil || state == nil {
		return DeviceLookup{}, err
	}
	out := DeviceLookup{Client: &state.Client}
	if state.Status == domain.DevicePending {
		out.Valid = true
		out.Remaining = int(domain.DeviceTTL.Seconds())
	}
	return out, nil
}

func (c *Console) PollDevice(ctx context.Context, code, ip string) (*domain.DevicePayload, error) {
	allowed, err := c.Sessions.RecordDevicePoll(ctx, code)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, domain.ErrDeviceSlow
	}
	state, err := c.Sessions.LoadDevice(ctx, code)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, domain.ErrDeviceExpired
	}
	if state.Status == domain.DevicePending {
		return nil, domain.ErrDevicePending
	}
	// Check the digest before consumption. A database failure must leave
	// the only copy of the approved payload available to the next poll.
	if p := state.Payload; p != nil && p.Token != "" {
		live, err := c.Accounts.DeviceTokenLive(ctx, p.TokenID, domain.OAuthDigest(p.Token))
		if err != nil {
			return nil, err
		}
		if !live {
			if _, err := c.Sessions.ConsumeDevice(ctx, code); err != nil {
				return nil, err
			}
			return nil, domain.ErrDeviceReplaced
		}
	}
	terminal, err := c.Sessions.ConsumeDevice(ctx, code)
	if err != nil {
		return nil, err
	}
	if terminal == nil {
		return nil, domain.ErrDeviceExpired
	}
	if terminal.Status == domain.DeviceDenied {
		return nil, domain.ErrDeviceDenied
	}
	p := terminal.Payload
	if p == nil || p.Token == "" || state.Payload == nil || state.Payload.TokenID != p.TokenID || state.Payload.Token != p.Token {
		return nil, domain.ErrDeviceExpired
	}
	if ip != "" && state.IP != "" && ip != state.IP {
		slog.WarnContext(ctx, "oauth.device_code_cross_ip_poll", "audit", true, "token_id", p.TokenID, "client_id", state.Client, "created_ip", state.IP, "poll_ip", ip)
	}
	return p, nil
}
func (c *Console) pendingDevice(ctx context.Context, userCode string) (*domain.DeviceState, error) {
	state, err := c.Sessions.LookupDevice(ctx, userCode)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, domain.ErrDeviceUnknown
	}
	if state.Status != domain.DevicePending {
		return nil, domain.ErrDeviceResolved
	}
	return state, nil
}

func deviceRandom(size int) string {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *Console) DenyDevice(ctx context.Context, userCode string) error {
	state, err := c.pendingDevice(ctx, userCode)
	if err != nil {
		return err
	}
	if err = c.Sessions.ResolveDevice(ctx, state.Code, deviceRandom(16), nil); err != nil {
		return err
	}
	slog.InfoContext(ctx, "oauth.device_deny", "audit", true, "client_id", state.Client)
	return nil
}

func (c *Console) ApproveDevice(ctx context.Context, subject domain.ConsoleSubject, userCode string) error {
	state, err := c.pendingDevice(ctx, userCode)
	if err != nil {
		return err
	}
	profile, err := c.Accounts.Profile(ctx, subject.AccountID)
	if errors.Is(err, domain.ErrSession) || subject.ID == "" {
		return domain.ErrDeviceStateLost
	}
	if err != nil {
		return err
	}
	spaces, err := c.Accounts.OpenMemberships(ctx, profile.ID)
	if err != nil {
		return err
	}
	payload := domain.DevicePayload{Subject: "account", Account: &domain.DeviceAccount{ID: profile.ID, Name: profile.Name, Email: profile.Email}, Workspaces: make([]domain.DeviceWorkspace, 0, len(spaces))}
	var current string
	for _, space := range spaces {
		payload.Workspaces = append(payload.Workspaces, domain.DeviceWorkspace{ID: space.ID, Name: space.Name, Role: space.Role})
		if space.ID == subject.ID {
			payload.Default = &space.ID
		}
		if space.Current && current == "" {
			current = space.ID
		}
	}
	if payload.Default == nil && len(spaces) > 0 {
		v := cmp.Or(current, spaces[0].ID)
		payload.Default = &v
	}
	return c.withDeviceApproval(ctx, state, profile.Email, "dify:account", func(owner string) error {
		if err := c.issueDevice(ctx, state, owner, &payload); err != nil {
			return err
		}
		slog.InfoContext(ctx, "oauth.device_approve", "audit", true, "account_id", profile.ID, "workspace_id", subject.ID, "client_id", state.Client, "token_id", payload.TokenID)
		return nil
	})
}
