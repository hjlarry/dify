package transport_test

import (
	"context"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type notificationsFixture struct {
	commercial.CommunityPorts
	account, id string
	dismissed   int
	err         error
}

func (f *notificationsFixture) ActiveNotifications(_ context.Context, account string) ([]commercial.Notification, error) {
	f.account = account
	if f.dismissed > 0 || f.err != nil {
		return nil, f.err
	}
	return []commercial.Notification{
		{ID: "first", Frequency: "once", Contents: []commercial.NotificationContent{
			{Language: "ja-JP", Lang: "ja-JP", Title: "通知"},
			{Language: "en-US", Lang: "en-US", Title: "News"},
			{Language: "zh-Hans", Lang: "zh-Hans", Title: "新闻", Subtitle: "新", Body: "内容", TitlePicURL: "图"},
		}},
		{ID: "second", Frequency: "every_page_load", Contents: []commercial.NotificationContent{
			{Language: "zh-Hant", Lang: "zh-Hant", Title: "主題"}, {Language: "fr-FR", Lang: "fr-FR", Title: "Sujet"},
		}},
		{ID: "empty", Frequency: "once"},
	}, nil
}
func (f *notificationsFixture) DismissNotification(_ context.Context, account, id string) error {
	f.account = account
	f.id = id
	if f.err == nil {
		f.dismissed++
	}
	return f.err
}
func TestNotificationJourney(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	b := &notificationsFixture{}
	f.auth.SaaS = b
	const path = "/console/api/notification"
	const dismiss = path + "/dismiss"
	const form = `{"notification_id":"first","account_id":"other"}`
	f.expect("GET", path, "", nil, 401)
	f.expect("POST", dismiss, form, nil, 401)
	f.expect("POST", dismiss, `{}`, jar, 422)
	for lang, title := range map[string]string{"": "News", "invalid": "News", "fr-FR": "News", "zh-Hans": "新闻", "ja-JP": "通知"} {
		result := payload(f.expect("GET", path+"?language="+lang+"&account_id=other", "", jar, 200))
		items := result["notifications"].([]any)
		if result["should_show"] != true || len(items) != 3 || b.account != who["account"] || b.dismissed != 0 {
			t.Fatal(result)
		}
		one := items[0].(map[string]any)
		if len(one) != 7 || one["title"] != title || one["notification_id"] != "first" || one["frequency"] != "once" {
			t.Fatal(one)
		}
		if lang == "zh-Hans" && (one["subtitle"] != "新" || one["body"] != "内容" || one["title_pic_url"] != "图") {
			t.Fatal(one)
		}
		if (items[1].(map[string]any)["title"] == "Sujet") != (lang == "fr-FR") {
			t.Fatal(items)
		}
		if lang == "" || lang == "invalid" {
			lang = "en-US"
		}
		if items[2].(map[string]any)["lang"] != lang {
			t.Fatal(items)
		}
	}
	b.err = commercial.ErrBillingUnavailable
	f.expect("GET", path, "", jar, 503)
	f.expect("POST", dismiss, form, jar, 503)
	b.err = nil
	if result := payload(f.expect("POST", dismiss, form, jar, 200)); result["result"] != "success" || b.account != who["account"] || b.id != "first" || b.dismissed != 1 {
		t.Fatal(result)
	}
	if r := payload(f.expect("GET", path, "", jar, 200)); r["should_show"] != false || len(r["notifications"].([]any)) != 0 {
		t.Fatal(r)
	}
}
func TestNotificationEditions(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	f.expect("GET", "/console/api/notification", "", jar, 404)
	f.expect("POST", "/console/api/notification/dismiss", `{"notification_id":"id"}`, jar, 404)
}
