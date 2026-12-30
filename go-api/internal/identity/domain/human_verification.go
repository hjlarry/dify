package domain

import "context"

var (
	ErrHumanVerification       = Reject(400, "turnstile_verification_failed", "Turnstile verification failed. Please try again.")
	ErrVerificationUnavailable = Reject(503, "turnstile_service_unavailable", "Turnstile verification is temporarily unavailable. Please try again later.")
)

type HumanVerifier interface {
	Verify(ctx context.Context, token, ip, action string) error
}
