package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	xhtml "golang.org/x/net/html"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type Mailer interface {
	Send(ctx context.Context, id, to, subject, body string) error
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Linkify))

func plainText(value string) string {
	z := xhtml.NewTokenizer(strings.NewReader(value))
	var out strings.Builder
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return out.String()
		case xhtml.TextToken:
			out.Write(z.Text())
		}
	}
}

// Match the v1 mail renderer's allowlist. Embedded images are stripped so
// reading a message cannot contact a tracking endpoint supplied by a form.
func mailBody(body string) (string, error) {
	var raw bytes.Buffer
	if err := markdown.Convert([]byte(plainText(body)), &raw); err != nil {
		return "", err
	}
	z := xhtml.NewTokenizer(&raw)
	var out strings.Builder
	for {
		kind := z.Next()
		switch kind {
		case xhtml.ErrorToken:
			return out.String(), nil
		case xhtml.TextToken:
			out.WriteString(html.EscapeString(string(z.Text())))
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken, xhtml.EndTagToken:
			tag := z.Token()
			switch tag.Data {
			case "a", "br", "code", "em", "h1", "h2", "h3", "h4", "h5", "h6", "li", "ol", "p", "pre", "strong", "table", "tbody", "td", "th", "thead", "tr", "ul":
			default:
				continue
			}
			var attrs []xhtml.Attribute
			for _, a := range tag.Attr {
				if tag.Data == "a" && a.Key == "href" {
					u, err := url.Parse(a.Val)
					if err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "mailto" || !u.IsAbs() && strings.HasPrefix(a.Val, "/form/")) {
						attrs = append(attrs, a)
					}
				} else if tag.Data == "a" && a.Key == "title" || (tag.Data == "td" || tag.Data == "th") && a.Key == "align" {
					attrs = append(attrs, a)
				}
			}
			tag.Attr = attrs
			out.WriteString(tag.String())
		}
	}
}

func (s Forms) Deliver(ctx context.Context) (bool, error) {
	if s.Mail == nil {
		return false, nil
	}
	msg, claimed, err := s.Store.ClaimMail(ctx, s.Timeout())
	if err != nil || !claimed {
		return claimed, err
	}
	if msg.Token != "" && msg.Address != "" {
		err = s.send(ctx, msg, nil)
	}
	if ack := s.Store.SettleMail(ctx, msg, err != nil); ack != nil {
		return true, ack
	}
	return true, err
}

// Allow the documented email placeholder names. An inserted value is data
// and cannot introduce further substitutions.
var mailField = regexp.MustCompile(`\{\{\s*(form_id|form_link|form_token|form_content|node_title|workflow_run_id|recipient_email)\s*\}\}`)

func (s Forms) send(ctx context.Context, msg domain.FormMail, f *domain.FormRecord) error {
	link := strings.TrimRight(s.WebURL, "/") + "/form/" + url.PathEscape(msg.Token)
	msg.Body = strings.ReplaceAll(msg.Body, "{{#url#}}", link)
	if f != nil {
		values := map[string]string{"form_id": f.ID, "form_link": link, "form_token": msg.Token, "form_content": f.Definition.Rendered, "node_title": f.Definition.Title, "workflow_run_id": f.Run, "recipient_email": msg.Address}
		replace := func(key string) string { return values[strings.TrimSpace(key[2:len(key)-2])] }
		msg.Subject = mailField.ReplaceAllStringFunc(msg.Subject, replace)
		msg.Body = mailField.ReplaceAllStringFunc(msg.Body, replace)
	}
	body, err := mailBody(msg.Body)
	if err != nil {
		return err
	}
	subject := strings.Join(strings.Fields(plainText(msg.Subject)), " ")
	return s.Mail.Send(ctx, msg.Recipient, msg.Address, subject, body)
}

func (s Forms) TestDelivery(ctx context.Context, j domain.Job, in engine.Invocation, method string) error {
	fail := func(reason string) error { return identity.Reject(400, "invalid_param", reason) }
	if method == "" {
		return fail("Delivery method not found.")
	}
	deliveries, _, err := buildDeliveries(ctx, s.Store, j, in, method)
	if err != nil {
		return err
	}
	d := deliveries[0]
	if s.Mail == nil {
		return fail("Mail client is not initialized.")
	}
	if len(d.Recipients) == 0 {
		return fail("No recipients configured for delivery method.")
	}
	now := time.Now().UTC()
	def, expires, err := nodes.RenderForm(in, now)
	if err != nil {
		return err
	}
	f := domain.FormRecord{ID: in.ID, Tenant: j.Owner.Tenant, App: j.Owner.App, Node: in.Node.ID, Status: "waiting", Created: now, Expires: expires, Definition: def}
	if err = s.Store.SaveTestForm(ctx, j.Owner.Principal(), j.Definition, f, d); err != nil {
		return err
	}
	var m deliveryMethod
	if json.Unmarshal(d.Payload, &m) != nil {
		return domain.ErrFormData
	}
	for _, r := range d.Recipients {
		var item channelItem
		if json.Unmarshal(r.Payload, &item) != nil {
			return domain.ErrFormData
		}
		msg := domain.FormMail{Recipient: r.ID, Address: item.Email, Subject: m.Config.Subject, Body: m.Config.Body, Token: r.Token}
		if err = s.send(ctx, msg, &f); err != nil {
			return err
		}
	}
	return nil
}
