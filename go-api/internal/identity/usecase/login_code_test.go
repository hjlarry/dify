package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type signInProbe []string

func (p *signInProbe) Verify(_ context.Context, token, ip, action string) error {
	*p = append(*p, action)
	if token == "" {
		return domain.ErrHumanVerification
	}
	return nil
}

func TestSignInChallenge(t *testing.T) {
	c := &Console{}
	check := func(token string, verify bool, want error) {
		t.Helper()
		if err := c.verifySignIn(t.Context(), token, "127.0.0.1", verify); !errors.Is(err, want) {
			t.Fatal(err)
		}
	}
	check("", false, nil)
	c.Config.Edition = "CLOUD"
	check("", false, domain.ErrVerificationUnavailable)
	p := signInProbe{}
	c.Human = &p
	check("", false, domain.ErrHumanVerification)
	check("send", false, nil)
	check("", true, nil)
	check("check", true, nil)
	c.Config.TurnstileVerifyRequired = true
	check("", true, domain.ErrHumanVerification)
	c.Config.Edition = "ENTERPRISE"
	check("", true, nil)
	if !slices.Equal(p, signInProbe{"signin_code", "signin_code", "signin_code_verify", "signin_code_verify"}) {
		t.Fatal(p)
	}
}
