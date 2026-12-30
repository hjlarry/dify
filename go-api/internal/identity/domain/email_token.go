package domain

import (
	"context"
	"time"
)

type EmailAccount struct{ ID, Email, Name, Status, Language string }

var (
	ErrChangeRate           = Reject(429, "email_change_rate_limit_exceeded", "Too many email change emails have been sent. Please try again in 1 minutes.")
	ErrChangeLimited        = Reject(429, "email_change_limit", "Too many failed email change attempts. Please try again in 24 hours.")
	ErrLoginCodeUnavailable = Reject(503, "email_code_login_service_unavailable", "Email code verification is temporarily unavailable. Please try again later.")
	ErrLoginCodeRate        = Reject(429, "email_code_login_rate_limit_exceeded", "Too many login emails have been sent. Please try again in 5 minutes.")
	ErrAccountMissing       = Reject(400, "account_not_found", "Account not found.")
	ErrRegisterRate         = Reject(429, "email_register_rate_limit_exceeded", "Too many email register emails have been sent. Please try again in 1 minutes.")
	ErrRegisterLimited      = Reject(429, "email_register_limit", "Too many failed email register attempts. Please try again in 24 hours.")
	ErrEmailToken           = Reject(400, "invalid_or_expired_token", "The token is invalid or has expired.")
	ErrPasswordMismatch     = Reject(400, "password_mismatch", "The passwords do not match.")
	ErrResetRate            = Reject(429, "password_reset_rate_limit_exceeded", "Too many password reset emails have been sent. Please try again in 1 minutes.")
	ErrResetLimited         = Reject(429, "email_password_reset_limit", "Too many failed password reset attempts. Please try again in 24 hours.")
	ErrSendIP               = Reject(429, "email_send_ip_limit", "Too many emails have been sent from this IP address recently. Please try again later.")
	ErrEmailCode            = Reject(400, "email_code_error", "Email code is invalid or expired.")
	ErrEmailMismatch        = Reject(400, "invalid_email", "The email address is not valid.")
	ErrOwnerRequired        = Reject(400, "not_owner", "You are not the owner of the workspace.")
	ErrOwnerSelf            = Reject(400, "cannot_transfer_owner_to_self", "You cannot transfer ownership to yourself.")
	ErrOwnerNotMember       = Reject(400, "member_not_in_tenant", "The member is not in the workspace.")
	ErrTransferRate         = Reject(429, "owner_transfer_rate_limit_exceeded", "Too many owner transfer emails have been sent. Please try again in 1 minutes.")
	ErrTransferLocked       = Reject(429, "owner_transfer_limit", "Too many failed owner transfer attempts. Please try again in 24 hours.")
)

// Keep the legacy account_id nullable. Old verified owner transfer tokens
// have a null account_id. Newly issued tokens carry an explicit subject and scope.
type EmailToken struct {
	// Only the operation issuing a replacement needs the preceding proof.
	Predecessor *EmailToken `json:"-"`
	OldEmail    string      `json:"old_email,omitempty"`
	ChangePhase string      `json:"email_change_phase,omitempty"`
	Token       string      `json:"-"`
	Snapshot    string      `json:"-"`
	Type        string      `json:"token_type"`
	Account     *string     `json:"account_id"`
	Email       string      `json:"email"`
	Code        string      `json:"code"`
	Phase       string      `json:"phase,omitempty"`
	Subject     string      `json:"subject,omitempty"`
	Workspace   string      `json:"workspace_id,omitempty"`
}

type EmailTokens interface {
	ActiveLoginChallenge(ctx context.Context, email, token string) (bool, error)
	CreateLoginChallenge(ctx context.Context, token EmailToken, attempts int, ttl time.Duration, mail *AccountMail) error
	VerifyLoginChallenge(ctx context.Context, email, token, code string, attempts int) error
	ClaimRegistration(context.Context, EmailToken) (string, error)
	SettleRegistration(context.Context, EmailToken, string, bool) error
	EmailIPLimited(context.Context, string, int) (bool, error)
	ReserveEmail(context.Context, string, string, int, time.Duration) (int, error)
	EmailFailures(context.Context, string, string) (int, error)
	RecordEmailFailure(context.Context, string, string, time.Duration) error
	CreateEmailToken(context.Context, EmailToken, time.Duration, *AccountMail) error
	ReadEmailToken(context.Context, string, string) (EmailToken, error)
	ExchangeEmailToken(context.Context, EmailToken, *EmailToken, time.Duration, string) error
}
