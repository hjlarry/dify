package httpclient_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestEducationBilling(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("billing auth")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/education/verify":
			switch q.Get("account_id") {
			case "a":
				_, _ = fmt.Fprint(w, `{"status":"eligible","token":"proof"}`)
			case "b":
				_, _ = fmt.Fprint(w, `{"status":"not_eligible","token":"ignore"}`)
			case "malformed":
				_, _ = fmt.Fprint(w, `{"status":"eligible"}`)
			case "down":
				w.WriteHeader(503)
			default:
				w.WriteHeader(400)
				_, _ = fmt.Fprintf(w, `{"reason":%q}`, q.Get("account_id"))
			}
		case "POST /v1/education":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 5 || body["account_id"] != "a" || body["curr_tenant_id"] != "t" || body["token"] != "proof" || body["institution"] != "大学" || body["role"] != "student" {
				t.Error("wrong application")
			}
			_, _ = fmt.Fprint(w, `{"message":"done"}`)
		case "GET /v1/education/status":
			if q.Get("account_id") != "a" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"is_student":true,"result":true,"expire_at":"2026-01-01T08:00:00+08:00","allow_refresh":false,"can_redeem_discount":true}`)
		case "GET /v1/education/autocomplete":
			if q.Get("keywords") != "大 + 学" || q.Get("page") != "2" || q.Get("limit") != "5" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"data":["大学"],"curr_page":2,"has_next":false}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	c, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if v, err := c.VerifyEducation(ctx, "a"); err != nil || v.Token == nil || *v.Token != "proof" {
		t.Fatal(err)
	}
	if v, err := c.VerifyEducation(ctx, "b"); err != nil || v.Token != nil || v.Status != "not_eligible" {
		t.Fatal(err)
	}
	if msg, err := c.ActivateEducation(ctx, commercial.EducationActivation{Account: "a", Tenant: "t", Role: "student", Institution: "大学", Token: "proof"}); err != nil || msg != "done" {
		t.Fatal(err)
	}
	if v, err := c.EducationStatus(ctx, "a"); err != nil || !v.Result || !v.Student || v.Refresh || !v.Redeem || v.ExpireAt == nil || *v.ExpireAt != 1767225600 {
		t.Fatal(err, v)
	}
	if v, err := c.EducationInstitutions(ctx, "大 + 学", 2, 5); err != nil || v.Page != 2 || v.More || len(v.Data) != 1 || v.Data[0] != "大学" {
		t.Fatal(err, v)
	}
	for reason, want := range map[string]error{"malformed": commercial.ErrBillingResponse, "down": commercial.ErrBillingUnavailable, "INVALID_TENANT_ID": commercial.ErrBillingResponse, "EDUCATION_VERIFY_FAILED": commercial.ErrEducationVerify, "EDUCATION_CREATE_FAILED": commercial.ErrEducationActivate, "REQUEST_IN_PROGRESS": commercial.ErrBillingBusy} {
		if _, err = c.VerifyEducation(ctx, reason); !errors.Is(err, want) {
			t.Error(reason, err)
		}
	}
}
