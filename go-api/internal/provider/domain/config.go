package domain

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Scope struct{ Tenant, Account string }
type Target struct {
	Provider    ID
	Model, Type string
}

func NormalizeType(t string) string {
	switch t {
	case "text-generation":
		return "llm"
	case "embeddings":
		return "text-embedding"
	case "reranking":
		return "rerank"
	}
	return t
}

func TypeNames(t string) []string {
	switch t {
	case "llm":
		return []string{t, "text-generation"}
	case "text-embedding":
		return []string{t, "embeddings"}
	case "rerank":
		return []string{t, "reranking"}
	}
	return []string{t}
}

func ValidType(t string) bool {
	switch t {
	case "llm", "text-embedding", "rerank", "speech2text", "moderation", "tts":
		return true
	}
	return false
}

func (t Target) Valid() bool {
	return t.Provider.Check("") == nil && len(t.Provider.String()) <= 255 && ((t.Type == "" && t.Model == "") ||
		(ValidType(t.Type) && strings.TrimSpace(t.Model) != "" && utf8.RuneCountInString(t.Model) <= 255))
}

type Credential struct {
	ID        string `json:"credential_id"`
	Name      string `json:"credential_name"`
	Encrypted string `json:"-"`
}

type Binding struct {
	ID, CredentialID string
	Valid            bool
}

type Quota struct {
	Binding
	Name        string
	Limit, Used *int64
	Unit        string
	Models      []string
	Hosted      Credentials `json:"-"`
}

type Configuration struct {
	Saved     map[Target][]Credential
	Custom    map[Target]Binding
	System    map[ID][]Quota
	Preferred map[ID]string
	Enabled   map[Target]bool
	Defaults  map[string]Target
}

func NewConfiguration() Configuration {
	return Configuration{Saved: map[Target][]Credential{}, Custom: map[Target]Binding{}, System: map[ID][]Quota{},
		Preferred: map[ID]string{}, Enabled: map[Target]bool{}, Defaults: map[string]Target{}}
}

func (c Configuration) Credential(t Target, id string) (Credential, bool) {
	for _, saved := range c.Saved[t] {
		if saved.ID == id {
			return saved, true
		}
	}
	return Credential{}, false
}

func (c Configuration) Active(t Target) (Credential, bool) {
	b := c.Custom[t]
	if !b.Valid || b.CredentialID == "" {
		return Credential{}, false
	}
	return c.Credential(t, b.CredentialID)
}

func (c Configuration) IsEnabled(t Target) bool {
	enabled, set := c.Enabled[t]
	return !set || enabled
}

func (c Configuration) Runtime(t Target) (Credential, bool) {
	if !c.IsEnabled(t) {
		return Credential{}, false
	}
	if m, ok := c.Active(t); ok {
		return m, true
	}
	// An explicit credential outside this principal's scope cannot silently
	// select a different key and charge a different account.
	if b, ok := c.Custom[t]; ok && b.Valid && b.CredentialID != "" {
		return Credential{}, false
	}
	return c.Active(Target{Provider: t.Provider})
}

type Operation string

const (
	Create      Operation = "create"
	Update      Operation = "update"
	Remove      Operation = "remove"
	Activate    Operation = "activate"
	AddModel    Operation = "add-model"
	RemoveModel Operation = "remove-model"
)

type Edit struct {
	Target              Target
	Action              Operation
	ID, Name            string
	Encrypted, Previous string
}

var apiKeyName = regexp.MustCompile(`^API KEY\s+(\d+)$`)

func (e Edit) Validate(c Configuration) (string, error) {
	if !e.Target.Valid() || utf8.RuneCountInString(e.Name) > 30 {
		return "", ErrInvalid
	}
	switch e.Action {
	case RemoveModel:
		if e.Target.Model == "" {
			return "", ErrInvalid
		}
		return "", nil
	case Create:
		if e.ID != "" || e.Encrypted == "" {
			return "", ErrInvalid
		}
	case Activate, AddModel, Update, Remove:
		if uuid.Validate(e.ID) != nil {
			return "", ErrInvalid
		}
		saved, exists := c.Credential(e.Target, e.ID)
		if !exists {
			return "", ErrCredentialMissing
		}
		if e.Action == AddModel && e.Target.Model == "" {
			return "", ErrInvalid
		}
		if e.Action != Update {
			return saved.Name, nil
		}
		if saved.Encrypted != e.Previous {
			return "", ErrCredentialChanged
		}
		if e.Encrypted == "" {
			return "", ErrInvalid
		}
		if e.Name == "" {
			return saved.Name, nil
		}
	default:
		return "", ErrInvalid
	}
	last := 0
	for _, cred := range c.Saved[e.Target] {
		if cred.ID != e.ID && e.Name != "" && e.Name == cred.Name {
			return "", ErrInvalid
		}
		if m := apiKeyName.FindStringSubmatch(strings.TrimSpace(cred.Name)); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > last {
				last = n
			}
		}
	}
	if e.Name == "" {
		return fmt.Sprintf("API KEY %d", last+1), nil
	}
	return e.Name, nil
}

type Store interface {
	DefaultPluginStore
	RuntimeProviderCredential(ctx context.Context, tenant string, provider ID, credential string) (string, error)
	RuntimeBuiltinCredential(ctx context.Context, tenant, provider, credential string) (ToolCredential, error)
	ActivateForEnterprise(ctx context.Context, tenant string, target Target, credential string) error
	ClearEndpointCache(ctx context.Context, tenant, identity string) error
	TriggerValidationStore
	TriggerLogs(ctx context.Context, sc Scope, id ID, key string) ([]TriggerLog, error)
	DueTriggers(ctx context.Context, credentialsDue, subscriptionDue int64, after string, batch int32) ([]TriggerRef, error)
	RenewTrigger(ctx context.Context, ref TriggerRef, renew func(context.Context, TriggerRenewal) error) error
	CreateTriggerSubscription(ctx context.Context, sc Scope, sub TriggerSubscription) error
	EditTriggerSubscription(ctx context.Context, sc Scope, id ID, key string, remove bool, mutate TriggerMutation) error
	CreateTriggerDraft(ctx context.Context, sc Scope, id ID, draft TriggerDraft) error
	EditTriggerDraft(ctx context.Context, sc Scope, id ID, key string, patch TriggerPatch, consume bool, after func(context.Context, TriggerDraft) error) error
	TriggerSubscriptions(ctx context.Context, sc Scope, provider ID, subscription string) ([]TriggerSubscription, error)
	TriggerDraft(ctx context.Context, sc Scope, provider ID, id string) (*TriggerDraft, error)
	RemovePluginCredentials(ctx context.Context, tenant, plugin string) error
	InvalidatePluginCatalog(ctx context.Context, tenant string)
	CachedUpgradeSnapshots(context.Context, []string) map[string]*UpgradeSnapshot
	CacheUpgradeSnapshots(context.Context, map[string]*UpgradeSnapshot) error
	CachedPluginVersions(context.Context, []string) map[string]*PluginVersion
	CachePluginVersions(context.Context, []PluginVersion)
	HasPluginUpgrades(context.Context, time.Time) (bool, error)
	SchedulePluginUpgrades(context.Context, time.Time) (int64, error)
	ClaimPluginUpgrade(context.Context) (*PluginUpgrade, error)
	FinishPluginUpgrade(context.Context, PluginUpgrade) error
	PluginAutoUpgrade(context.Context, string, string) (UpgradeSettings, error)
	SavePluginAutoUpgrade(context.Context, string, string, UpgradeSettings) error
	ExcludePluginUpgrade(context.Context, string, string, string) error
	ToolStore
	OAuthClientStore
	Permissions(context.Context, string) (PluginPermissions, error)
	SavePermissions(context.Context, string, PluginPermissions) error
	Read(context.Context, Scope) (Configuration, error)
	Edit(context.Context, Scope, Edit) (string, error)
	SetEnabled(context.Context, Scope, Target, bool) error
	Prefer(context.Context, Scope, ID, string) error
	SetDefault(context.Context, Scope, Target) error
	ReplaceDefaults(context.Context, Scope, []Target) error
}
