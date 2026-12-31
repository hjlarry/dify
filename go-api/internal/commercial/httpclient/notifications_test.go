package httpclient_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const notifyAccount = "11111111-1111-4111-8111-111111111111"
const notificationID = "22222222-2222-4222-8222-222222222222"

func TestNotificationContract(t *testing.T) {
	var dismissed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("missing billing identity")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/notifications/active":
			if r.URL.RawQuery != "account_id="+notifyAccount {
				t.Error("wrong account")
			}
			if dismissed.Load() {
				_, _ = fmt.Fprint(w, `{"shouldShow":false,"notifications":[]}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"shouldShow":true,"notifications":[{"notificationId":%q,"contents":{"en-US":{"lang":"en-US","title":"News","subtitle":"","body":"Body","titlePicUrl":"image"}},"isGlobal":false,"frequency":"once"}]}`, notificationID)
		case "POST /v1/notifications/" + notificationID + "/dismiss":
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 2 || payload["accountId"] != notifyAccount || payload["notificationId"] != notificationID || dismissed.Swap(true) {
				t.Error("wrong notification dismissal")
			}
			_, _ = fmt.Fprint(w, `{"success":true}`)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer srv.Close()
	exerciseNotificationContract(t, srv.URL)
}

func exerciseNotificationContract(t *testing.T, base string) {
	t.Helper()
	c, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: base + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for range 2 {
		got, err := c.ActiveNotifications(ctx, notifyAccount)
		if err != nil || len(got) != 1 || got[0].ID != notificationID || got[0].Frequency != "once" || len(got[0].Contents) != 1 || got[0].Contents[0] != (commercial.NotificationContent{Language: "en-US", Lang: "en-US", Title: "News", Body: "Body", TitlePicURL: "image"}) {
			t.Fatal(got, err)
		}
	}
	if err := c.DismissNotification(ctx, notifyAccount, notificationID); err != nil {
		t.Fatal(err)
	}
	if got, err := c.ActiveNotifications(ctx, notifyAccount); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, id := range []string{"", ".", "..", "a/b", "a\\b"} {
		if !errors.Is(c.DismissNotification(ctx, notifyAccount, id), commercial.ErrBillingResponse) {
			t.Fatal(id)
		}
	}
}

func TestNotificationOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("account_id") {
		case "snake":
			_, _ = fmt.Fprint(w, `{"should_show":true,"notifications":[{"notification_id":"id","frequency":"every_page_load","is_global":true,"contents":{"zh-Hans":{"title":"标题","lang":"zh-Hans","subtitle":"","body":"","title_pic_url":"图"},"de-DE":{"lang":"","title":"","subtitle":"","body":"","title_pic_url":""}}}]}`)
		case "broken":
			_, _ = fmt.Fprint(w, `{"shouldShow":true,"notifications":[{"notificationId":"id","frequency":"once","isGlobal":false,"contents":{"en-US":{}}}]}`)
		case "missing":
			_, _ = fmt.Fprint(w, `{}`)
		default:
			http.Error(w, "private upstream detail", http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	c, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	items, err := c.ActiveNotifications(t.Context(), "snake")
	if err != nil || len(items) != 1 || len(items[0].Contents) != 2 || items[0].Contents[0].Language != "zh-Hans" || items[0].Contents[0].TitlePicURL != "图" {
		t.Fatal(items, err)
	}
	for id, want := range map[string]error{"broken": commercial.ErrBillingResponse, "missing": commercial.ErrBillingResponse, "down": commercial.ErrBillingUnavailable} {
		if _, err := c.ActiveNotifications(t.Context(), id); !errors.Is(err, want) {
			t.Fatal(id, err)
		}
	}
}
