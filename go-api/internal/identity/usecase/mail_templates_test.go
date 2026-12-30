package usecase

import (
	"strings"
	"testing"
)

func TestAccountMailTemplates(t *testing.T) {
	messages, err := accountCopy()
	if err != nil || len(messages) != 19 {
		t.Fatal(len(messages), err)
	}
	values := map[string]string{"account_name": "Alice", "login_url": "https://console.example.org/signin", "reset_password_url": "https://console.example.org/reset-password", "sign_up_url": "https://console.example.org/signup", "app_name": "<script>", "expires_at": "2026-01-01 00:01 UTC", "download_url": "https://console.example.org/log-exports/task", "inviter_name": "<img onerror='x'>", "url": "https://console.example.org/activate?token=special", "code": "123456", "WorkspaceName": "<script>", "NewOwnerEmail": "a@example.org"}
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
