package transport_test

import (
	"context"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

const educationPath = "/console/api/account/education"

type educationBilling struct {
	commercial.CommunityPorts
	account                          string
	application                      commercial.EducationActivation
	page, limit, verified, activated int
	err                              error
}

func (b *educationBilling) VerifyEducation(_ context.Context, account string) (commercial.EducationEligibility, error) {
	b.account = account
	b.verified++
	return commercial.EducationEligibility{Status: "not_eligible"}, b.err
}
func (b *educationBilling) ActivateEducation(_ context.Context, in commercial.EducationActivation) (string, error) {
	b.application = in
	b.activated++
	return "done", b.err
}
func (b *educationBilling) EducationStatus(_ context.Context, account string) (commercial.EducationStatus, error) {
	b.account = account
	return commercial.EducationStatus{Result: true, Student: true, Redeem: true}, b.err
}
func (b *educationBilling) EducationInstitutions(_ context.Context, keywords string, page, limit int) (commercial.Institutions, error) {
	b.page, b.limit = page, limit
	return commercial.Institutions{Data: []string{keywords}, Page: page}, b.err
}

func TestEducationJourney(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	b := &educationBilling{}
	f.auth.SaaS = b
	const verify = educationPath + "/verify"
	const search = educationPath + "/autocomplete"
	const form = `{"token":"code","institution":"大学","role":"student","account_id":"another","curr_tenant_id":"another"}`
	f.expect("GET", verify, "", nil, 401)
	f.expect("POST", educationPath, `{"token":"a"}`, jar, 422)
	f.expect("GET", search, "", jar, 422)
	f.expect("GET", search+"?keywords=&page=wrong", "", jar, 422)
	if v := payload(f.expect("GET", search+"?keywords=foo%2Bbar", "", jar, 200)); b.page != 0 || b.limit != 20 || v["data"].([]any)[0] != "foo+bar" {
		t.Fatal(v)
	}
	if v := payload(f.expect("GET", search+"?keywords=&page=3&limit=5", "", jar, 200)); b.page != 3 || b.limit != 5 || v["curr_page"] != float64(3) {
		t.Fatal(v)
	}
	if v := payload(f.expect("GET", educationPath, "", jar, 200)); v["is_student"] != true || v["can_redeem_discount"] != true || v["expire_at"] != nil || b.account != who["account"] {
		t.Fatal(v)
	}
	for range 10 {
		if v := payload(f.expect("GET", verify, "", jar, 200)); v["status"] != "not_eligible" || len(v) != 1 || b.account != who["account"] {
			t.Fatal(v)
		}
		if v := payload(f.expect("POST", educationPath, form, jar, 200)); v["message"] != "done" {
			t.Fatal(v)
		}
	}
	if v := payload(f.expect("GET", verify, "", jar, 429)); v["code"] != "education_verify_limit" {
		t.Fatal(v)
	}
	if v := payload(f.expect("POST", educationPath, form, jar, 429)); v["code"] != "education_activate_limit" {
		t.Fatal(v)
	}
	a := b.application
	if a.Account != who["account"] || a.Tenant != who["tenant"] || a.Institution != "大学" || a.Token != "code" || a.Role != "student" || b.verified != 10 || b.activated != 10 {
		t.Fatal("invalid activation or quota")
	}
	f.expect("GET", educationPath, "", jar, 200)
}

func TestEducationAdmission(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	f.expect("POST", educationPath, "", jar, 404)
	f.expect("GET", educationPath+"/autocomplete", "", jar, 404)
	f.auth.Config.Edition = "CLOUD"
	jar = collect(f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200))
	b := &educationBilling{}
	f.auth.SaaS = b
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{commercial.ErrEducationVerify, 400, "education_verify_failed"},
		{commercial.ErrEducationActivate, 400, "education_activate_failed"},
		{commercial.ErrBillingBusy, 429, "billing_request_in_progress"},
		{commercial.ErrBillingResponse, 502, "billing_operation_failed"},
		{commercial.ErrBillingUnavailable, 503, "billing_unavailable"},
	} {
		b.err = tt.err
		if v := payload(f.expect("GET", educationPath+"/verify", "", jar, tt.status)); v["code"] != tt.code {
			t.Fatal(v)
		}
	}
}
