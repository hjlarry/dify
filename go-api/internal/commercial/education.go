package commercial

import (
	"context"
	"errors"
)

type EducationPort interface {
	VerifyEducation(context.Context, string) (EducationEligibility, error)
	ActivateEducation(context.Context, EducationActivation) (string, error)
	EducationStatus(context.Context, string) (EducationStatus, error)
	EducationInstitutions(ctx context.Context, keywords string, page, limit int) (Institutions, error)
}
type EducationEligibility struct {
	Status string  `json:"status"`
	Token  *string `json:"token,omitempty"`
}
type EducationActivation struct {
	Account     string `json:"account_id"`
	Tenant      string `json:"curr_tenant_id"`
	Institution string `json:"institution"`
	Role        string `json:"role"`
	Token       string `json:"token"`
}
type EducationStatus struct {
	Result   bool   `json:"result"`
	Student  bool   `json:"is_student"`
	ExpireAt *int64 `json:"expire_at"`
	Refresh  bool   `json:"allow_refresh"`
	Redeem   bool   `json:"can_redeem_discount"`
}
type Institutions struct {
	Data []string `json:"data"`
	Page int      `json:"curr_page"`
	More bool     `json:"has_next"`
}

var (
	ErrEducationDisabled  = errors.New("education is only available in Cloud")
	ErrEducationVerify    = errors.New("education verification failed")
	ErrEducationActivate  = errors.New("education activation failed")
	ErrBillingBusy        = errors.New("billing request in progress")
	ErrBillingResponse    = errors.New("invalid billing response")
	ErrBillingUnavailable = errors.New("billing service unavailable")
)

func (CommunityPorts) VerifyEducation(context.Context, string) (EducationEligibility, error) {
	return EducationEligibility{}, ErrEducationDisabled
}
func (CommunityPorts) ActivateEducation(context.Context, EducationActivation) (string, error) {
	return "", ErrEducationDisabled
}
func (CommunityPorts) EducationStatus(context.Context, string) (EducationStatus, error) {
	return EducationStatus{}, ErrEducationDisabled
}
func (CommunityPorts) EducationInstitutions(context.Context, string, int, int) (Institutions, error) {
	return Institutions{}, ErrEducationDisabled
}
