package usecase

import (
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"strings"
	"testing"
)

func TestAccountMailTemplates(t *testing.T) {
	messages, err := accountCopy()
	if err != nil || len(messages) != 19 {
		t.Fatal(len(messages), err)
	}
	values := map[string]string{"userName": "owner@example.org", "queue_name": "dataset", "queue_length": "201", "threshold": "200", "alert_time": "2026-01-02 18:30:00", "email": "future@example.org", "account_name": "Alice", "login_url": "https://console.example.org/signin", "reset_password_url": "https://console.example.org/reset-password", "sign_up_url": "https://console.example.org/signup", "app_name": "<script>", "expires_at": "2026-01-01 00:01 UTC", "download_url": "https://console.example.org/log-exports/task", "inviter_name": "<img onerror='x'>", "url": "https://console.example.org/activate?token=special", "code": "123456", "WorkspaceName": "<script>", "NewOwnerEmail": "a@example.org"}
	for locale := range messages {
		for kind := range messages["en-US"] {
			branded, err := (mailBrand{Title: "Sample", Enabled: true}).message(kind, locale, "", "account@example.org", values)
			if err != nil || branded.Subject == "" || strings.Contains(branded.HTML, "https://assets.dify.ai/images/logo.png") {
				t.Fatalf("branded %s %s: %v", locale, kind, err)
			}
			msg, err := (mailBrand{Title: "Dify"}).message(kind, locale, "", "account@example.org", values)
			if err != nil || msg.Subject == "" || strings.Contains(msg.HTML, "<script>") || strings.Contains(msg.HTML, "<img onerror") || strings.Contains(msg.HTML, "ZgotmplZ") || strings.Contains(msg.HTML, "{application_title}") {
				t.Fatalf("%s %s: %v", locale, kind, err)
			}
			if locale == "ar-TN" && !strings.Contains(msg.HTML, `dir="rtl"`) {
				t.Fatal("RTL layout", kind)
			}
			if kind == "invite_member" && !strings.Contains(msg.HTML, values["url"]) {
				t.Fatal("link", locale)
			}
		}
	}
	msg, err := (mailBrand{"ACME", true}).message("invite_member", "zh_CN", "zh-Hans,en-US", "owner@example.org", values)
	if err != nil || !strings.Contains(msg.HTML, `lang="zh-Hans"`) || !strings.Contains(msg.Subject, "ACME") || strings.Contains(msg.HTML, "assets.dify.ai") {
		t.Fatal(msg.Subject, err)
	}
	if got, _ := messages.resolve("invite_member", "zh_HK", "en-US"); got != "en-US" {
		t.Fatal(got)
	}
	if got, _ := messages.resolve("invite_member", "zh_HK", ""); got != "zh-Hant" {
		t.Fatal(got)
	}
}

func TestChangeEmailTemplates(t *testing.T) {
	values := map[string]string{"code": "001234", "email": "new@example.org"}
	for _, branded := range []bool{true, false} {
		b := mailBrand{Title: "Studio", Enabled: branded}
		for _, kind := range []string{"change_email_old", "change_email_new", "change_email_completed"} {
			m, err := b.message(kind, "en-US", "", values["email"], values)
			if err != nil {
				t.Fatal(kind, err)
			}
			if kind == "change_email_completed" {
				if !strings.Contains(m.HTML, values["email"]) || strings.Contains(m.HTML, "mailto:support@dify.ai") == branded {
					t.Error("completion notice", branded)
				}
			} else if !strings.Contains(m.HTML, values["code"]) || strings.Count(m.HTML, `<p class="text">`) < 3 {
				t.Error(kind, branded)
			}
		}
	}
}

func TestDeletionTemplates(t *testing.T) {
	for _, kind := range []string{"account_deletion_verification", "account_deletion_success"} {
		for _, locale := range []string{"en-US", "zh-Hans", "ar"} {
			m, err := (mailBrand{Title: "Dify"}).message(kind, locale, "", "alice@example.org", map[string]string{"code": "000032", "email": "alice@example.org"})
			if err != nil || m.Subject == "" || strings.Contains(m.HTML, "000032") != (kind == "account_deletion_verification") {
				t.Error(kind, locale, err)
			}
		}
	}
}

func TestDisabledDocumentsMail(t *testing.T) {
	sink := &exportSink{}
	c := Console{Mail: sink}
	c.Config.ConsoleWebURL = "https://example.org/"
	list := []domain.DisabledDocuments{{Dataset: "<script>{{document_count}}", Count: 3}, {Dataset: "研发文档", Count: 17}}
	if err := c.SendDisabledDocuments(t.Context(), "admin@example.org", "zh_CN", list); err != nil || len(sink.mails) != 1 {
		t.Fatal(err)
	}
	m := sink.mails[0]
	if m.Subject != "Dify 知识库自动禁用通知" || !strings.Contains(m.HTML, "<title>文档已禁用通知</title>") || !strings.Contains(m.HTML, "&lt;script&gt;{{document_count}}：3 篇文档") || !strings.Contains(m.HTML, "研发文档：17 篇文档") || !strings.Contains(m.HTML, "https://example.org/datasets") {
		t.Fatal("bad localized document details")
	}
}
