package usecase

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type exportRecipient struct {
	domain.AccountStore
	profile domain.AccountProfile
}

func (a *exportRecipient) Profile(_ context.Context, id string) (domain.AccountProfile, error) {
	if id != a.profile.ID {
		return domain.AccountProfile{}, domain.ErrSession
	}
	return a.profile, nil
}

type exportSink struct{ mails []domain.AccountMail }

func (s *exportSink) Send(ctx context.Context, id, to, subject, body string) error {
	s.mails = append(s.mails, domain.AccountMail{ID: id, To: to, Subject: subject, HTML: body})
	return nil
}

func TestAccountMailExport(t *testing.T) {
	lang := "zh_CN"
	accounts := &exportRecipient{profile: domain.AccountProfile{ID: "requester", Email: "current@example.org", Language: &lang}}
	sink := &exportSink{}
	c := Console{Accounts: accounts, Mail: sink}
	c.Config.ConsoleWebURL = "https://console.example.org/"
	n := &domain.LogExportNotice{Account: "requester", Path: "/log-exports/tenant/workflow/app/task", AppName: "A&B", Expires: time.Now().Add(time.Hour)}
	item := domain.AccountMail{ID: "receipt", Export: n}
	send := func() {
		t.Helper()
		if err := c.deliverAccountMail(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}
	send()
	if len(sink.mails) != 1 {
		t.Fatal(sink.mails)
	}
	msg := sink.mails[0]
	if msg.ID != item.ID || msg.To != accounts.profile.Email || msg.Subject != "日志导出已完成" || !strings.Contains(msg.HTML, "A&amp;B") || !strings.Contains(msg.HTML, "https://console.example.org"+n.Path) || !strings.Contains(msg.HTML, n.Expires.UTC().Format("2006-01-02 15:04 UTC")) {
		t.Fatal(msg.To, msg.Subject)
	}
	accounts.profile.Email = "updated@example.org"
	accounts.profile.Language = nil
	n.AppName = ""
	send()
	if len(sink.mails) != 2 || sink.mails[1].To != accounts.profile.Email || !strings.Contains(sink.mails[1].HTML, "Your CSV export is ready to download.") {
		t.Fatal(len(sink.mails))
	}
	n.Account = "deleted"
	send()
	n.Account = accounts.profile.ID
	n.Expires = time.Now().Add(-time.Minute)
	send()
	if len(sink.mails) != 2 {
		t.Fatal(len(sink.mails))
	}
}
