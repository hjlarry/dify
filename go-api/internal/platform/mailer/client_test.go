package mailer

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSMTP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	for k, v := range map[string]string{"MAIL_TYPE": "smtp", "MAIL_DEFAULT_SEND_FROM": "Dify <dify@example.org>", "SMTP_SERVER": "127.0.0.1", "SMTP_PORT": port, "SMTP_LOCAL_HOSTNAME": "client.local", "SMTP_USE_TLS": "false", "SMTP_OPPORTUNISTIC_TLS": "false", "SMTP_USERNAME": "", "SMTP_PASSWORD": ""} {
		t.Setenv(k, v)
	}
	c, err := Configured()
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			result <- ""
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(4 * time.Second))
		r := textproto.NewReader(bufio.NewReader(conn))
		fmt.Fprint(conn, "220 test.local ESMTP\r\n")
		for _, prefix := range []string{"EHLO client.local", "MAIL FROM:<dify@example.org>", "RCPT TO:<test@example.org>", "DATA"} {
			line, err := r.ReadLine()
			if err != nil || !strings.HasPrefix(line, prefix) {
				result <- line
				return
			}
			if prefix == "DATA" {
				fmt.Fprint(conn, "354 data\r\n")
			} else {
				fmt.Fprint(conn, "250 OK\r\n")
			}
		}
		raw, _ := r.ReadDotBytes()
		fmt.Fprint(conn, "250 accepted\r\n")
		result <- string(raw)
		// Deliberate disconnect before QUIT.
	}()
	if err = c.Send(t.Context(), "id", "test@example.org", "请审核", "<b>一</b>"); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(<-result))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := (&mime.WordDecoder{}).DecodeHeader(msg.Header.Get("Subject"))
	body, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil || subject != "请审核" || strings.TrimSpace(string(body)) != "<b>一</b>" || msg.Header.Get("Message-ID") != "<id@example.org>" {
		t.Fatal(msg.Header, string(body), err)
	}
	if err = c.Send(t.Context(), "id", "test@example.org\r\nBcc: wrong@example.org", "title", ""); !errors.Is(err, ErrDelivery) {
		t.Fatal(err)
	}
	t.Setenv("SMTP_OPPORTUNISTIC_TLS", "true")
	if _, err = Configured(); err == nil {
		t.Fatal("STARTTLS without TLS")
	}
}

func TestMailHTTP(t *testing.T) {
	for _, kind := range []string{"resend", "sendgrid"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture" || r.Method != "POST" {
					t.Error("authentication")
				}
				if kind == "resend" && (r.URL.Path != "/emails" || r.Header.Get("Idempotency-Key") != "id") {
					t.Error("resend path")
				}
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				if kind == "sendgrid" && (b["personalizations"] == nil || b["content"] == nil || b["html"] != nil) {
					t.Error("sendgrid shape")
				}
				if b["subject"] == "bad" {
					w.WriteHeader(429)
					return
				}
				if b["subject"] == "redirect" {
					http.Redirect(w, r, "/elsewhere", 307)
					return
				}
				w.WriteHeader(202)
			}))
			defer server.Close()
			t.Setenv("MAIL_TYPE", kind)
			t.Setenv("MAIL_DEFAULT_SEND_FROM", "Dify <bot@example.org>")
			t.Setenv("RESEND_API_KEY", "fixture")
			t.Setenv("RESEND_API_URL", server.URL)
			t.Setenv("SENDGRID_API_KEY", "fixture")
			c, err := Configured()
			if err != nil {
				t.Fatal(err)
			}
			if kind == "sendgrid" {
				c.endpoint = server.URL
			}
			for _, subj := range []string{"ok", "bad", "redirect"} {
				if err = c.Send(t.Context(), "id", "test@example.org", subj, "<b>ok</b>"); (err == nil) != (subj == "ok") {
					t.Fatal(err)
				}
			}
		})
	}
}
