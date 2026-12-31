package usecase

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type channelItem struct {
	Type      string `json:"type"`
	Reference string `json:"reference_id,omitempty"`
	User      string `json:"user_id,omitempty"`
	Email     string `json:"email,omitempty"`
	Channel   string `json:"channel_id,omitempty"`
}
type recipientConfig struct {
	All    *bool         `json:"include_bound_group,omitempty"`
	Legacy bool          `json:"whole_workspace,omitempty"`
	Items  []channelItem `json:"items"`
}
type channelConfig struct {
	Recipients recipientConfig `json:"recipients"`
	Debug      bool            `json:"debug_mode,omitempty"`
	Subject    string          `json:"subject,omitempty"`
	Body       string          `json:"body,omitempty"`
	Provider   string          `json:"provider,omitempty"`
	Message    string          `json:"message,omitempty"`
}
type deliveryMethod struct {
	ID      string        `json:"id"`
	Type    string        `json:"type"`
	Enabled *bool         `json:"enabled"`
	Config  channelConfig `json:"config"`
}

func newRecipient(kind string, attrs engine.Fields) domain.Recipient {
	attrs["TYPE"] = kind
	data, _ := json.Marshal(attrs)
	var token [16]byte
	_, _ = rand.Read(token[:])
	return domain.Recipient{ID: uuid.NewString(), Kind: kind, Payload: data, Token: base64.RawURLEncoding.EncodeToString(token[:])}
}

type Membership interface {
	FormMembers(context.Context, string, bool, []string) (map[string]string, error)
}

func emailRecipients(ctx context.Context, store Membership, j domain.Job, c *channelConfig) ([]domain.Recipient, error) {
	cfg := &c.Recipients
	all := cfg.Legacy
	if cfg.All != nil {
		all = *cfg.All
	}
	if c.Debug && j.Origin == "debugger" {
		all = false
		cfg.Items = []channelItem{{Type: "member", Reference: j.Owner.User}}
	}
	cfg.All, cfg.Legacy = &all, false
	var ids, external []string
	for i := range cfg.Items {
		item := &cfg.Items[i]
		switch item.Type {
		case "member":
			item.Reference, item.User = cmp.Or(item.Reference, item.User), ""
			ids = append(ids, item.Reference)
		case "external":
			external = append(external, item.Email)
		default:
			return nil, domain.ErrFormData
		}
	}
	members, err := store.FormMembers(ctx, j.Owner.Tenant, all, ids)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{"": true}
	var out []domain.Recipient
	for _, id := range slices.Sorted(maps.Keys(members)) {
		addr := members[id]
		if !seen[addr] {
			out = append(out, newRecipient("email_member", engine.Fields{"user_id": id, "email": addr}))
			seen[addr] = true
		}
	}
	for _, addr := range external {
		if !seen[addr] {
			out = append(out, newRecipient("email_external", engine.Fields{"email": addr}))
			seen[addr] = true
		}
	}
	return out, nil
}

func buildDeliveries(ctx context.Context, store Membership, j domain.Job, in engine.Invocation, testID string) ([]domain.Delivery, bool, error) {
	var config struct {
		Methods []deliveryMethod `json:"delivery_methods"`
	}
	if err := in.Node.Decode(&config); err != nil {
		return nil, false, domain.ErrFormData
	}
	console := j.Origin == "debugger" || j.Origin == "explore"
	display := j.Origin == "debugger"
	var out []domain.Delivery
	enabled := true
	for _, m := range config.Methods {
		if testID != "" {
			if m.ID != testID {
				continue
			}
			if m.Type != "email" {
				return nil, false, identity.Reject(400, "invalid_param", "Delivery method does not support test send.")
			}
		} else if m.Enabled != nil && !*m.Enabled {
			continue
		}
		m.Enabled = &enabled
		if m.ID == "" {
			m.ID = uuid.NewString()
		}
		if uuid.Validate(m.ID) != nil {
			return nil, false, domain.ErrFormData
		}
		d := domain.Delivery{ID: uuid.NewString(), Kind: m.Type, Config: m.ID}
		switch m.Type {
		case "webapp":
			display = true
			if console {
				continue
			}
			d.Recipients = []domain.Recipient{newRecipient("standalone_web_app", engine.Fields{})}
		case "email":
			recipients, err := emailRecipients(ctx, store, j, &m.Config)
			if err != nil {
				return nil, false, err
			}
			d.Recipients = recipients
			parts := in.Variables.Render(m.Config.Body)
			if parts.Sensitive() {
				return nil, false, domain.ErrFormData
			}
			m.Config.Body = parts.Text()
		case "im":
			switch m.Config.Provider {
			case "slack", "teams", "discord":
			default:
				return nil, false, domain.ErrFormData
			}
			for _, r := range m.Config.Recipients.Items {
				if (r.Type != "channel" || r.Channel == "" || r.User != "") && (r.Type != "user" || r.User == "" || r.Channel != "") {
					return nil, false, domain.ErrFormData
				}
				d.Recipients = append(d.Recipients, newRecipient("instant_message", engine.Fields{"provider": m.Config.Provider, "recipient_kind": r.Type, "channel_id": optional(r.Channel), "user_id": optional(r.User)}))
			}
		default:
			return nil, false, domain.ErrFormData
		}
		d.Payload, _ = json.Marshal(m)
		out = append(out, d)
		if testID != "" {
			return out, false, nil
		}
	}
	if testID != "" {
		return nil, false, identity.Reject(400, "invalid_param", "Delivery method not found.")
	}
	internal := func(kind string) {
		var account any
		if j.Owner.Role == "account" {
			account = j.Owner.User
		}
		r := newRecipient(kind, engine.Fields{"account_id": account})
		out = append(out, domain.Delivery{ID: uuid.NewString(), Kind: "webapp", Payload: json.RawMessage(`{"type":"console","internal":true}`), Recipients: []domain.Recipient{r}})
	}
	if console && display {
		internal("console")
	}
	internal("backstage")
	return out, display, nil
}
