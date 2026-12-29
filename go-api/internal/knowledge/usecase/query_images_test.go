package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type imageRecords struct {
	Uploads
	row domain.Upload
}

func (s imageRecords) Upload(context.Context, string, string) (domain.Upload, error) {
	return s.row, nil
}

func TestQueryImageGrant(t *testing.T) {
	c := domain.Caller{Tenant: "abcdef12-0000-4000-8000-123456789abc", App: "87654321-0000-4000-8000-123456789abc", User: uuid.NewString(), Role: "end-user"}
	u := domain.Upload{Tenant: c.Tenant, ID: "12345678-0000-4000-8000-123456789abc", Role: "end_user", Actor: c.User, Media: "IMAGE/JPEG; charset=x", Size: 128}
	f := Files{Preview: crypto.Preview{Secret: "query-image-test"}, Store: imageRecords{row: u}}
	now := time.Unix(1728000000, 0)
	subject := "dify-app:" + c.App
	// Dify 1.21.1 _encode_workflow_query_image_grant, exp 1728000300.
	for tool, sig := range map[bool]string{true: "2aFstJWLvWDzjC8_XlM0c1jxQIdTOVfM9GTXzvNdaZE", false: "6HF0YuBcdCRtGeF_IhQ2dBmQXWMRwgrpzYU9beme2os"} {
		image, err := f.GrantQueryImage(c, u, tool, now)
		if err != nil || image.Media != "image/jpeg" || !strings.HasSuffix(image.Grant, "."+sig) {
			t.Fatal("mismatched reference", err)
		}
		raw, _ := json.Marshal(image)
		if strings.Contains(string(raw), sig) {
			t.Fatal("serialized grant")
		}
		got, err := f.verifyImageGrant(image.Grant, c.Tenant, subject, u.ID, now.Add(299*time.Second))
		if err != nil || got != tool {
			t.Fatal(got, err)
		}
		for _, args := range [][4]string{{image.Grant + "a", c.Tenant, subject, u.ID}, {image.Grant, "other", subject, u.ID}, {image.Grant, c.Tenant, "different", u.ID}, {image.Grant, c.Tenant, subject, "different"}} {
			if _, err = f.verifyImageGrant(args[0], args[1], args[2], args[3], now); err == nil {
				t.Fatal("grant crossed scope")
			}
		}
		if _, err = f.verifyImageGrant(image.Grant, c.Tenant, subject, u.ID, now.Add(300*time.Second)); err == nil {
			t.Fatal("expired")
		}
	}
	p := domain.SpacePrincipal{Caller: c, Channel: "agent"}
	check := func(ok, signed bool) {
		t.Helper()
		got, err := f.AgentQueryImage(t.Context(), p, u.ID)
		if (err == nil) != ok || (got.Grant != "") != signed {
			t.Fatal("scope mismatch", err)
		}
	}
	check(true, true)
	p.User = uuid.NewString()
	check(false, false)
	p.Role, p.Channel = "account", "interactive"
	check(false, false)
	u.Actor, u.Role = p.User, "account"
	f.Store = imageRecords{row: u}
	check(true, false)
	for _, bad := range []domain.Upload{{Media: "image/svg+xml", Size: 1}, {Media: "image/png", Size: 0}, {Media: "image/webp", Size: 10<<20 + 1}, {Media: "image/gif", Size: 1, AgentRun: "foreign"}} {
		bad.ID, bad.Tenant = u.ID, u.Tenant
		if _, err := f.GrantQueryImage(c, bad, false, now); err == nil {
			t.Fatal("accepted invalid image")
		}
	}
}
