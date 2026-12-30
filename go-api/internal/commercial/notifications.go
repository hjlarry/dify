package commercial

import "context"

type Notifications interface {
	ActiveNotifications(context.Context, string) ([]Notification, error)
	DismissNotification(ctx context.Context, account, id string) error
}

type Notification struct {
	ID, Frequency string
	Contents      []NotificationContent
}

// Language is the map key. Lang is the independently supplied content tag.
type NotificationContent struct {
	Language, Lang, Title, Subtitle, Body, TitlePicURL string
}

func (CommunityPorts) ActiveNotifications(context.Context, string) ([]Notification, error) {
	return nil, ErrBillingUnavailable
}
func (CommunityPorts) DismissNotification(context.Context, string, string) error {
	return ErrBillingUnavailable
}
