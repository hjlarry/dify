package usecase

import (
	"bytes"
	"context"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	xhtml "golang.org/x/net/html"
	"html"
	"net/url"
	"strings"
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
		link := strings.TrimRight(s.WebURL, "/") + "/form/" + url.PathEscape(msg.Token)
		var body string
		body, err = mailBody(strings.ReplaceAll(msg.Body, "{{#url#}}", link))
		if err == nil {
			subject := strings.Join(strings.Fields(plainText(msg.Subject)), " ")
			err = s.Mail.Send(ctx, msg.Recipient, msg.Address, subject, body)
		}
	}
	if ack := s.Store.SettleMail(ctx, msg, err != nil); ack != nil {
		return true, ack
	}
	return true, err
}
