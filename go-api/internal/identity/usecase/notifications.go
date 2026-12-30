package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type NotificationList struct {
	Show  bool           `json:"should_show"`
	Items []Notification `json:"notifications"`
}

type Notification struct {
	ID          string `json:"notification_id"`
	Frequency   string `json:"frequency"`
	Language    string `json:"lang"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	Body        string `json:"body"`
	TitlePicURL string `json:"title_pic_url"`
}

func (c *Console) Notifications(ctx context.Context, account, language string) (NotificationList, error) {
	batch, err := c.SaaS.ActiveNotifications(ctx, account)
	if err != nil {
		return NotificationList{}, err
	}
	language, _ = domain.LanguageZone(language)
	out := NotificationList{Show: len(batch) != 0, Items: make([]Notification, 0, len(batch))}
	for _, item := range batch {
		out.Items = append(out.Items, localizeNotification(item, language))
	}
	return out, nil
}

func localizeNotification(item commercial.Notification, language string) Notification {
	var chosen commercial.NotificationContent
	for i, content := range item.Contents {
		if content.Language == language {
			chosen = content
			break
		}
		if i == 0 || content.Language == "en-US" {
			chosen = content
		}
	}
	if chosen.Lang == "" {
		chosen.Lang = language
	}
	return Notification{ID: item.ID, Frequency: item.Frequency, Language: chosen.Lang, Title: chosen.Title, Subtitle: chosen.Subtitle, Body: chosen.Body, TitlePicURL: chosen.TitlePicURL}
}
