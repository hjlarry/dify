// Package mailer sends one pre-rendered message to the configured deployment
// provider. Application services decide who receives it and when to retry.
package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

var ErrDelivery = errors.New("mail delivery failed")

type Client struct {
	kind, from, endpoint, apiKey      string
	server, local, username, password string
	port                              int
	secure, startTLS                  bool
	http                              *http.Client
}

func Configured() (*Client, error) {
	kind := os.Getenv("MAIL_TYPE")
	if kind == "" {
		return nil, nil
	}
	c := &Client{kind: kind, from: os.Getenv("MAIL_DEFAULT_SEND_FROM")}
	if _, err := address(c.from); err != nil {
		return nil, errors.New("invalid MAIL_DEFAULT_SEND_FROM")
	}
	switch c.kind {
	case "smtp":
		c.server, c.local = os.Getenv("SMTP_SERVER"), os.Getenv("SMTP_LOCAL_HOSTNAME")
		c.port = 465
		if s := os.Getenv("SMTP_PORT"); s != "" {
			c.port, _ = strconv.Atoi(s)
		}
		c.secure, _ = strconv.ParseBool(os.Getenv("SMTP_USE_TLS"))
		c.startTLS, _ = strconv.ParseBool(os.Getenv("SMTP_OPPORTUNISTIC_TLS"))
		c.username, c.password = os.Getenv("SMTP_USERNAME"), os.Getenv("SMTP_PASSWORD")
		if c.server == "" || c.port < 1 || c.port > 65535 || c.startTLS && !c.secure {
			return nil, errors.New("invalid SMTP configuration")
		}
		return c, nil
	case "resend":
		c.apiKey = os.Getenv("RESEND_API_KEY")
		c.endpoint = strings.TrimRight(os.Getenv("RESEND_API_URL"), "/")
		if c.endpoint == "" {
			c.endpoint = "https://api.resend.com"
		}
		c.endpoint += "/emails"
	case "sendgrid":
		c.apiKey = os.Getenv("SENDGRID_API_KEY")
		c.endpoint = "https://api.sendgrid.com/v3/mail/send"
	default:
		return nil, errors.New("invalid MAIL_TYPE")
	}
	if c.apiKey == "" {
		return nil, errors.New("missing mail API key")
	}
	c.http = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c, nil
}

func address(s string) (*mail.Address, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, ErrDelivery
	}
	a, err := mail.ParseAddress(s)
	if err != nil || strings.ContainsAny(a.Address, "\r\n") {
		return nil, ErrDelivery
	}
	return a, nil
}

func (c *Client) Send(ctx context.Context, id, to, subject, html string) error {
	return c.SendMany(ctx, id, []string{to}, subject, html)
}

// SendMany submits one envelope for an inner mail request. Check every
// address before contacting the provider so a bad address cannot split it.
func (c *Client) SendMany(ctx context.Context, id string, to []string, subject, html string) error {
	from, err := address(c.from)
	if err != nil {
		return err
	}
	if len(to) == 0 || strings.ContainsAny(subject+id, "\r\n") {
		return ErrDelivery
	}
	recipients := make([]*mail.Address, len(to))
	for i, raw := range to {
		if recipients[i], err = address(raw); err != nil {
			return err
		}
	}
	if c.kind == "smtp" {
		return c.smtpSend(ctx, id, from, recipients, subject, html)
	}
	emails := make([]string, len(to))
	for i, recipient := range recipients {
		emails[i] = recipient.Address
	}
	body := map[string]any{"from": c.from, "to": emails, "subject": subject, "html": html}
	if c.kind == "sendgrid" {
		destinations := make([]map[string]string, len(to))
		for i, email := range emails {
			destinations[i] = map[string]string{"email": email}
		}
		body = map[string]any{"from": map[string]string{"name": from.Name, "email": from.Address},
			"personalizations": []any{map[string]any{"to": destinations}},
			"subject":          subject, "content": []any{map[string]string{"type": "text/html", "value": html}}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return ErrDelivery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return ErrDelivery
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if id != "" && c.kind == "resend" {
		req.Header.Set("Idempotency-Key", id)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrDelivery
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w (HTTP %d)", ErrDelivery, resp.StatusCode)
	}
	return nil
}

func (c *Client) smtpSend(ctx context.Context, id string, from *mail.Address, to []*mail.Address, subject, html string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addr := net.JoinHostPort(c.server, strconv.Itoa(c.port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return ErrDelivery
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return ErrDelivery
	}
	config := &tls.Config{ServerName: c.server, MinVersion: tls.VersionTLS12}
	var wire = conn
	if c.secure && !c.startTLS {
		wire = tls.Client(conn, config)
	}
	client, err := smtp.NewClient(wire, c.server)
	if err != nil {
		return ErrDelivery
	}
	defer func() { _ = client.Close() }()
	if c.local != "" && client.Hello(c.local) != nil {
		return ErrDelivery
	}
	if c.startTLS && client.StartTLS(config) != nil {
		return ErrDelivery
	}
	if c.username != "" && c.password != "" && client.Auth(smtp.PlainAuth("", c.username, c.password, c.server)) != nil {
		return ErrDelivery
	}
	if client.Mail(from.Address) != nil {
		return ErrDelivery
	}
	headers := make([]string, len(to))
	for i, dest := range to {
		if client.Rcpt(dest.Address) != nil {
			return ErrDelivery
		}
		headers[i] = dest.String()
	}
	writer, err := client.Data()
	if err != nil {
		return ErrDelivery
	}
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\n", from.String(), strings.Join(headers, ", "), mime.QEncoding.Encode("UTF-8", subject), time.Now().Format(time.RFC1123Z))
	if err != nil {
		return ErrDelivery
	}
	if id != "" {
		_, domain, _ := strings.Cut(from.Address, "@")
		if _, err = fmt.Fprintf(writer, "Message-ID: <%s@%s>\r\n", id, domain); err != nil {
			return ErrDelivery
		}
	}
	if _, err = io.WriteString(writer, "MIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n"); err != nil {
		return ErrDelivery
	}
	body := quotedprintable.NewWriter(writer)
	if _, err = io.WriteString(body, html); err != nil || body.Close() != nil || writer.Close() != nil {
		return ErrDelivery
	}
	// The server already accepted DATA. A disconnect during QUIT must not
	// cause a second copy to be sent.
	_ = client.Quit()
	return nil
}
