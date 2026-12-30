package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (c *billingClient) ActiveNotifications(ctx context.Context, account string) ([]commercial.Notification, error) {
	var out struct {
		Show       *bool `json:"shouldShow"`
		LegacyShow *bool `json:"should_show"`
		Items      []struct {
			ID           *string         `json:"notificationId"`
			LegacyID     *string         `json:"notification_id"`
			Global       *bool           `json:"isGlobal"`
			LegacyGlobal *bool           `json:"is_global"`
			Frequency    string          `json:"frequency"`
			Contents     json.RawMessage `json:"contents"`
		} `json:"notifications"`
	}
	if err := c.main.request(ctx, "GET", "/notifications/active", url.Values{"account_id": {account}}, nil, nil, &out); err != nil {
		return nil, billingFailure(err)
	}
	if out.Show == nil {
		out.Show = out.LegacyShow
	}
	if out.Show == nil || out.Items == nil {
		return nil, commercial.ErrBillingResponse
	}
	items := make([]commercial.Notification, 0, len(out.Items))
	for _, v := range out.Items {
		if v.ID == nil {
			v.ID = v.LegacyID
		}
		if v.ID == nil || v.Global == nil && v.LegacyGlobal == nil || v.Frequency != "once" && v.Frequency != "every_page_load" {
			return nil, commercial.ErrBillingResponse
		}
		contents, err := notificationContents(v.Contents)
		if err != nil {
			return nil, err
		}
		if *out.Show {
			items = append(items, commercial.Notification{ID: *v.ID, Frequency: v.Frequency, Contents: contents})
		}
	}
	return items, nil
}

// The final language fallback is the first translation on the wire.
func notificationContents(raw []byte) ([]commercial.NotificationContent, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, commercial.ErrBillingResponse
	}
	var contents []commercial.NotificationContent
	for dec.More() {
		key, err := dec.Token()
		lang, ok := key.(string)
		if err != nil || !ok {
			return nil, commercial.ErrBillingResponse
		}
		var x struct {
			Lang, Title, Subtitle, Body *string
			Picture                     *string `json:"titlePicUrl"`
			LegacyPicture               *string `json:"title_pic_url"`
		}
		if err := dec.Decode(&x); err != nil {
			return nil, commercial.ErrBillingResponse
		}
		if x.Picture == nil {
			x.Picture = x.LegacyPicture
		}
		if x.Lang == nil || x.Title == nil || x.Subtitle == nil || x.Body == nil || x.Picture == nil {
			return nil, commercial.ErrBillingResponse
		}
		contents = append(contents, commercial.NotificationContent{Language: lang, Lang: *x.Lang, Title: *x.Title, Subtitle: *x.Subtitle, Body: *x.Body, TitlePicURL: *x.Picture})
	}
	return contents, nil
}

func (c *billingClient) DismissNotification(ctx context.Context, account, id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return commercial.ErrBillingResponse
	}
	var out struct {
		Success *bool `json:"success"`
	}
	err := c.main.request(ctx, "POST", "/notifications/"+url.PathEscape(id)+"/dismiss", nil, nil, map[string]string{"accountId": account, "notificationId": id}, &out)
	if err != nil {
		return billingFailure(err)
	}
	if out.Success == nil {
		return commercial.ErrBillingResponse
	}
	return nil
}
