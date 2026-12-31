package domain

import (
	"context"
	"errors"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var (
	ErrLogin          = Reject(401, "authentication_failed", "Invalid email or password.")
	ErrLoginLimit     = Reject(429, "email_code_login_limit", "Too many incorrect password attempts. Please try again later.")
	ErrSession        = Reject(401, "unauthorized", "Invalid Authorization token.")
	ErrCSRF           = Reject(401, "unauthorized", "CSRF token is missing or invalid.")
	ErrBanned         = Reject(400, "account_banned", "Account is banned.")
	ErrNoWorkspace    = errors.New("workspace not found, please contact system admin to invite you to join in a workspace")
	ErrNotLinked      = Reject(403, "account_not_link_tenant", "Account not link tenant")
	ErrRefresh        = errtext.New("Invalid refresh token")
	ErrRefreshAccount = errtext.New("Invalid account")
	ErrSetupDone      = Reject(403, "already_setup", "Dify has been successfully installed. Please refresh the page or return to the dashboard homepage.")
	ErrInitRequired   = Reject(401, "not_init_validated", "Init validation has not been completed yet. Please proceed with the init validation process first.")
	ErrNotSetup       = Reject(401, "not_setup", "Dify has not been initialized and installed yet. Please proceed with the initialization and installation process first.")
)

type SetupState struct {
	At         *time.Time
	HasTenants bool
}
type Installation struct {
	AccountID, TenantID, InstanceID, Name, Email, Language, Zone, IP, Digest, Salt string
}
type LoginAccount struct {
	ID, Name, Email, Status, Digest, Salt string
	Invited, SetPassword, AccountOnly     bool
}
type AccountProfile struct {
	AvatarURL      *string `json:"avatar_url"`
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Email          string  `json:"email"`
	Avatar         *string `json:"avatar"`
	HasPassword    bool    `json:"is_password_set"`
	Language       *string `json:"interface_language"`
	Theme          *string `json:"interface_theme"`
	Zone           *string `json:"timezone"`
	LastLogin      *int64  `json:"last_login_at"`
	LastIP         *string `json:"last_login_ip"`
	CreatedAt      int64   `json:"created_at"`
	FirstWorkspace *int64  `json:"first_workspace_created_at"`
	HasOwnedTenant *bool   `json:"has_owned_tenant,omitempty"`
	HasTenant      *bool   `json:"has_tenant,omitempty"`
}
type ProfileUpdate struct{ Name, Avatar, Language, Theme, Zone *string }
type Workspace struct {
	ID, Name, Role, Status string
	Current                bool
	CreatedAt              int64
	LastOpened             *int64
	CustomConfig           *string
}
type ConsoleSubject struct {
	Uninitialized bool
	AccountID     string
	Workspace
}
type consoleKey struct{}

func WithConsole(ctx context.Context, s ConsoleSubject) context.Context {
	return context.WithValue(ctx, consoleKey{}, s)
}
func Console(ctx context.Context) (ConsoleSubject, bool) {
	s, ok := ctx.Value(consoleKey{}).(ConsoleSubject)
	return s, ok
}

type AccountStore interface {
	SocialAccount(ctx context.Context, provider, subject string) (LoginAccount, error)
	LinkSocialAccount(ctx context.Context, a LoginAccount, provider, subject string) error
	RecordEndUserHandoff(ctx context.Context, id string) error
	CompleteSocialLogin(ctx context.Context, a LoginAccount, provider, subject, ip string, initialize bool) error
	ProviderApplication(context.Context, string) (ProviderApplication, error)
	ProviderAccount(context.Context, string) (ProviderAccount, error)
	ExploreBanners(context.Context, string) ([]ExploreBanner, error)
	AccountTour(context.Context, ConsoleSubject, TourRollout) (TourState, error)
	PatchAccountTour(context.Context, ConsoleSubject, TourPatch) (TourState, error)
	RegisterAccount(context.Context, Registration) error
	SessionStatus(context.Context, string) (string, error)
	HasActiveWorkspace(ctx context.Context, account string) (bool, error)
	CompleteCodeLogin(ctx context.Context, account LoginAccount, ip string, initialize bool) error
	ProvisioningOwner(ctx context.Context, email string) (string, error)
	ProvisionWorkspace(ctx context.Context, owner string, in OwnerWorkspace) (ProvisionedWorkspace, error)
	ActivateWorkspace(context.Context, string, OwnerWorkspace) (WorkspaceActivation, error)
	PersonalStore
	OpenStore
	OAuthStore
	ActiveAccount(context.Context, string) error
	RefreshAccount(context.Context, string) error
	PersonalCandidates(context.Context, ConsoleSubject, PersonalFilter) ([]PersonalResource, error)
	AuthenticatePersonal(context.Context, string, func(string, string) bool) (PersonalGrant, error)
	InviteAccount(context.Context, string, string) (InviteAccount, error)
	PrepareInvitation(context.Context, ConsoleSubject, PrepareInvitation) (PreparedInvitation, error)
	CountMembers(context.Context, string) (int64, error)
	NonmemberEmails(context.Context, string, []string) (map[string]string, error)
	JoinWorkspaceMember(ctx context.Context, member InnerMember) (created bool, err error)
	MemberTarget(context.Context, string, string, string) (MemberTarget, error)
	InvalidateRoles(context.Context, string, string) error
	ChangeMemberRole(context.Context, MemberTarget, string, bool) error
	RemoveMember(context.Context, MemberTarget, bool, func(context.Context) error) error
	Members(ctx context.Context, tenant, api string, q MemberQuery) (MemberList, error)
	PolicyMaintainer(ctx context.Context, tenant, kind, id string) (string, error)
	MembershipForSync(ctx context.Context, tenant, operator, member string) (MemberTarget, error)
	AccessSyncPage(context.Context, AccessSync, int32) ([]string, error)
	PolicyProfiles(ctx context.Context, tenant string, ids []string) (map[string]Member, error)
	WebStore
	TokenStore
	Initialize(context.Context, ConsoleSubject, string, string, string) error
	Credentials(context.Context, string) (LoginAccount, error)
	ChangePassword(context.Context, string, string, string, string) error
	AvatarTenant(ctx context.Context, owner, file string, assigned bool) (string, error)
	InvitationDetails(context.Context, Invitation) (Invitation, error)
	Activate(context.Context, Invitation, Activation, int64) error
	Setup(context.Context) (SetupState, error)
	Install(context.Context, Installation) error
	CommunityInstance(context.Context) (Instance, error)
	RecordInstanceEvent(context.Context, Instance, bool, time.Time) error
	AccountEmailByID(context.Context, string) (string, error)
	EmailAccount(context.Context, string) (EmailAccount, error)
	EmailInUse(ctx context.Context, account, email string) (bool, error)
	ResetEmail(ctx context.Context, account, expected, email string) error
	Integrations(ctx context.Context, account string) (map[string]int64, error)
	ResetAccountPassword(context.Context, string, string, string, string) error
	Candidates(context.Context, string) ([]LoginAccount, error)
	CompleteLogin(context.Context, LoginAccount, string) error
	Identity(context.Context, string) (ConsoleSubject, error)
	Profile(context.Context, string) (AccountProfile, error)
	UpdateProfile(context.Context, string, ProfileUpdate) error
	Workspaces(context.Context, string) ([]Workspace, error)
	NetworkApps(ctx context.Context, tenant string, ids []string) (map[string]NetworkApp, error)
	MembershipIDs(ctx context.Context, account string) ([]string, error)
	UpdateWorkspace(context.Context, ConsoleSubject, WorkspaceChanges) (ConsoleSubject, error)
	HasWorkspaceManager(context.Context, string) (bool, error)
	AllWorkspaces(ctx context.Context, page, limit int) ([]WorkspaceEntry, int64, error)
	Switch(context.Context, string, string) (Workspace, error)
}

type Sessions interface {
	CachedLicense(context.Context) string
	CacheLicense(context.Context, string, time.Duration)
	DeviceSessions
	WithSocialIdentity(ctx context.Context, provider, subject, email string, action SocialClaim) error
	WithSocialAccount(ctx context.Context, id string, action SocialClaim) error
	IssueProviderCode(ctx context.Context, client, account string) (string, error)
	ExchangeProviderCode(ctx context.Context, client, code string) (ProviderTokens, error)
	RefreshProviderAccess(ctx context.Context, client, refresh string) (ProviderTokens, error)
	ResolveProviderAccess(ctx context.Context, client, token string) (string, error)
	WithWorkspaceQuota(context.Context, func(context.Context, func(context.Context) error) error) error
	MailQueue
	AccountDeletionQueue
	AccessQueue
	EmailTokens
	InvalidateOAuth(context.Context, ...string) error
	LoadMCPCode(ctx context.Context, code string) (*MCPAuthorizationCode, error)
	ReserveMCPCode(ctx context.Context, code, grant string) (bool, error)
	ReleaseMCPCode(ctx context.Context, code, grant string) error
	ReplayMCPCode(ctx context.Context, code string) (string, error)
	MCPCodeReplayed(ctx context.Context, code string) (bool, error)
	SaveMCPCode(ctx context.Context, code string, payload MCPAuthorizationCode) error
	CountMCPRegistrations(ctx context.Context, ip string, global bool) (count, retryAfter int, err error)
	// Reserve returns zero on admission, or the delay in seconds before a slot reopens.
	Reserve(context.Context, string, int, time.Duration) (int, error)
	WithComplianceLimit(ctx context.Context, sc ConsoleSubject, action func() error) error
	PendingInvitations(context.Context, string) ([]PendingInvitation, error)
	WithInvitations(context.Context, string, func(context.Context) error) error
	InvitationsRevoked(context.Context, string, string) (bool, error)
	ReplaceInvitations(context.Context, Invitation, *AccountMail, time.Duration) error
	QueueMemberRemoval(context.Context, string, string) error
	QueueWorkspaceSync(context.Context, string) error
	InvalidateBilling(context.Context, string) error
	Invitation(context.Context, InviteLookup) (Invitation, error)
	Claim(context.Context, Invitation) (Invitation, error)
	FinishClaim(context.Context, Invitation, bool) error
	Save(context.Context, string, string, string, time.Duration) error
	ResolveRefresh(context.Context, string) (string, error)
	Revoke(context.Context, string) error
	Limited(context.Context, string) (bool, error)
	Failure(context.Context, string, time.Duration) error
	Reset(context.Context, string) error
}

// NormalizedEmail is used for registration collision checks only. Login
// still matches the actual, verified delivery address.
func NormalizedEmail(email string) string {
	// Match Python str.lower and rpartition for stored addresses,
	// including Unicode and quoted local parts.
	email = cases.Lower(language.Und).String(email)
	split := strings.LastIndexByte(email, '@')
	if split < 0 {
		return email
	}
	name, host := email[:split], email[split+1:]
	name, _, _ = strings.Cut(name, "+")
	switch host {
	case "gmail.com", "googlemail.com":
		name = strings.ReplaceAll(name, ".", "")
		host = "gmail.com"
	case "icloud.com", "me.com", "mac.com":
		host = "icloud.com"
	case "protonmail.com", "proton.me", "pm.me", "protonmail.ch":
		name = strings.NewReplacer(".", "", "_", "", "-", "").Replace(name)
	case "outlook.com", "hotmail.com", "live.com", "msn.com":
	default:
		return email
	}
	return name + "@" + host
}

type WorkspaceEntry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"created_at"`
}
