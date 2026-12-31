package domain

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// PackageDownloadError reports an upstream rejection without exposing the
// signed redirect URL, the downloaded body or the operator's credentials.
type PackageDownloadError struct{ Status int }

func (e *PackageDownloadError) Error() string {
	if e.Status == 0 {
		return "Reached maximum retries for plugin package download"
	}
	if e.Status == 404 {
		return "file not found"
	}
	return fmt.Sprintf("Failed to download file: HTTP %d", e.Status)
}

func (e *PackageDownloadError) Unwrap() error { return ErrDaemon }

type PluginPermissions struct {
	Install string `json:"install_permission"`
	Debug   string `json:"debug_permission"`
}

func (p PluginPermissions) Valid() bool {
	valid := func(v string) bool { return v == "admins" || v == "everyone" || v == "noone" }
	return valid(p.Install) && valid(p.Debug)
}

type PluginList struct {
	Page, Size                 int
	Category, Search, Language string
	Tags                       []string
}

func PluginCategories() []string {
	return []string{"tool", "model", "extension", "agent-strategy", "datasource", "trigger"}
}

func ValidCategory(c string) bool {
	return slices.Contains(PluginCategories(), c)
}

type Plugins struct {
	List    []Object `json:"list"`
	Total   int      `json:"total"`
	HasMore bool     `json:"has_more"`
}

type Package struct {
	Identifier   string `json:"unique_identifier"`
	Manifest     Object `json:"manifest"`
	Verification Object `json:"verification"`
}

type Release struct {
	Repo    string `json:"repo"`
	Version string `json:"version"`
	File    string `json:"package"`
}

var releasePart = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._+~-]{0,254}$`)

func (g Release) Valid() bool {
	owner, repo, found := strings.Cut(g.Repo, "/")
	return found && releasePart.MatchString(owner) && releasePart.MatchString(repo) && releasePart.MatchString(g.Version) && releasePart.MatchString(g.File)
}

// The daemon validates the checksum-bearing identifier on each package action.
var pluginID = regexp.MustCompile(`^([a-z0-9_-]{1,64}/)?[a-z0-9_-]{1,255}$`)
var identifier = regexp.MustCompile(`^([a-z0-9_-]{1,64}/)?[a-z0-9_-]{1,255}:[0-9]{1,4}(\.[0-9]{1,4}){1,3}(-\w{1,16})?@[a-f0-9]{32,64}$`)

func ValidPluginID(id string) bool   { return pluginID.MatchString(id) }
func ValidIdentifier(id string) bool { return identifier.MatchString(id) }

type InstallationPolicy struct {
	Scope           string
	MarketplaceOnly bool
}

func (p InstallationPolicy) Check(pkg Package, want string) error {
	if !ValidIdentifier(pkg.Identifier) || pkg.Manifest == nil {
		return ErrProtocol
	}
	if want != "" && pkg.Identifier != want {
		return ErrProtocol
	}
	category, _ := pkg.Verification["authorized_category"].(string)
	switch p.Scope {
	case "all":
		return nil
	case "official_and_specific_partners":
		if category == "partner" {
			return nil
		}
		fallthrough
	case "official_only":
		if category == "langgenius" {
			return nil
		}
	}
	return ErrForbidden
}

type InstallRequest struct {
	Source string   `json:"source"`
	IDs    []string `json:"plugin_unique_identifiers"`
	Metas  []Object `json:"metas"`
}

type Manager interface {
	Endpoints(ctx context.Context, tenant, plugin string, page, size int) ([]Endpoint, error)
	ChangeEndpoint(ctx context.Context, sc Scope, edit EndpointChange) error
	DebuggingKey(ctx context.Context, tenant string) (string, error)
	Readme(ctx context.Context, tenant, identifier, language string) (string, error)
	Asset(ctx context.Context, tenant, identifier, name string) ([]byte, error)
	Plugins(context.Context, string, PluginList) (Plugins, error)
	Installed(context.Context, string, string) ([]string, error)
	ByPluginIDs(context.Context, string, []string) ([]Object, error)
	Missing(context.Context, string, []string) ([]Object, error)
	Manifest(context.Context, string, string) (Object, error)
	DecodePackage(context.Context, string, string) (Package, error)
	Upload(context.Context, string, []byte, bool, bool) (Package, []Object, error)
	Install(context.Context, string, InstallRequest) (Object, error)
	Uninstall(ctx context.Context, tenant, installation string) (bool, error)
	Upgrade(ctx context.Context, tenant, original string, installation InstallRequest) (Object, error)
	Tasks(ctx context.Context, tenant string, page, size int) ([]Object, error)
	Task(ctx context.Context, tenant, id string) (Object, error)
	DeleteTask(ctx context.Context, tenant, id, identifier string) (bool, error)
}

type UpgradeSettings struct {
	Setting string   `json:"strategy_setting"`
	Time    int32    `json:"upgrade_time_of_day"`
	Mode    string   `json:"upgrade_mode"`
	Exclude []string `json:"exclude_plugins"`
	Include []string `json:"include_plugins"`
}

// Missing rows present a disabled policy and a stable tenant slot. A read
// must not opt workspaces into automatic upgrades.
func AbsentUpgrade(tenant string) UpgradeSettings {
	return UpgradeSettings{Setting: "disabled", Time: DefaultUpgradeTime(tenant), Mode: "exclude", Exclude: []string{}, Include: []string{}}
}

// DefaultUpgradeTime assigns the same 15-minute UTC slot as the release.
func DefaultUpgradeTime(tenant string) int32 {
	digest := sha256.Sum256([]byte(tenant))
	slot := binary.BigEndian.Uint64(digest[:8]) % 96
	return int32(slot) * 900
}

func (u UpgradeSettings) Valid() bool {
	if u.Setting != "latest" && u.Setting != "disabled" && u.Setting != "fix_only" || u.Mode != "exclude" && u.Mode != "all" && u.Mode != "partial" {
		return false
	}
	return u.Exclude != nil && u.Include != nil
}
