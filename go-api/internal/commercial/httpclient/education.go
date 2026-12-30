package httpclient

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func educationError(err error) error {
	if err == nil {
		return nil
	}
	var upstream *ServiceError
	if errors.As(err, &upstream) {
		switch upstream.Reason {
		case "EDUCATION_VERIFY_FAILED":
			return commercial.ErrEducationVerify
		case "EDUCATION_CREATE_FAILED":
			return commercial.ErrEducationActivate
		case "REQUEST_IN_PROGRESS":
			return commercial.ErrBillingBusy
		}
		if upstream.Status != 408 && upstream.Status != 429 && upstream.Status < 500 {
			return commercial.ErrBillingResponse
		}
	}
	if errors.Is(err, errResponse) {
		return commercial.ErrBillingResponse
	}
	return commercial.ErrBillingUnavailable
}

func (c *billingClient) VerifyEducation(ctx context.Context, account string) (commercial.EducationEligibility, error) {
	var out commercial.EducationEligibility
	if err := c.main.request(ctx, "GET", "/education/verify", url.Values{"account_id": {account}}, nil, nil, &out); err != nil {
		return commercial.EducationEligibility{}, educationError(err)
	}
	switch out.Status {
	case "eligible":
		if out.Token == nil {
			return commercial.EducationEligibility{}, commercial.ErrBillingResponse
		}
	case "not_eligible":
		out.Token = nil
	default:
		return commercial.EducationEligibility{}, commercial.ErrBillingResponse
	}
	return out, nil
}

func (c *billingClient) ActivateEducation(ctx context.Context, in commercial.EducationActivation) (string, error) {
	var out struct {
		Message *string `json:"message"`
	}
	if err := c.main.request(ctx, "POST", "/education", nil, nil, in, &out); err != nil {
		return "", educationError(err)
	}
	if out.Message == nil {
		return "", commercial.ErrBillingResponse
	}
	return *out.Message, nil
}

func (c *billingClient) EducationStatus(ctx context.Context, account string) (commercial.EducationStatus, error) {
	var out struct {
		Result   *bool      `json:"result"`
		Student  *bool      `json:"is_student"`
		ExpireAt *time.Time `json:"expire_at"`
		Refresh  *bool      `json:"allow_refresh"`
		Redeem   *bool      `json:"can_redeem_discount"`
	}
	if err := c.main.request(ctx, "GET", "/education/status", url.Values{"account_id": {account}}, nil, nil, &out); err != nil {
		return commercial.EducationStatus{}, educationError(err)
	}
	if out.Result == nil || out.Student == nil || out.Refresh == nil || out.Redeem == nil {
		return commercial.EducationStatus{}, commercial.ErrBillingResponse
	}
	status := commercial.EducationStatus{Result: *out.Result, Student: *out.Student, Refresh: *out.Refresh, Redeem: *out.Redeem}
	if out.ExpireAt != nil {
		seconds := out.ExpireAt.Unix()
		status.ExpireAt = &seconds
	}
	return status, nil
}

func (c *billingClient) EducationInstitutions(ctx context.Context, keywords string, page, limit int) (commercial.Institutions, error) {
	var out struct {
		Data []string `json:"data"`
		Page *int     `json:"curr_page"`
		Next *bool    `json:"has_next"`
	}
	query := url.Values{"keywords": {keywords}, "page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(limit)}}
	if err := c.main.request(ctx, "GET", "/education/autocomplete", query, nil, nil, &out); err != nil {
		return commercial.Institutions{}, educationError(err)
	}
	if out.Next == nil || out.Page == nil {
		return commercial.Institutions{}, commercial.ErrBillingResponse
	}
	if out.Data == nil {
		out.Data = []string{}
	}
	return commercial.Institutions{Data: out.Data, Page: *out.Page, More: *out.Next}, nil
}
