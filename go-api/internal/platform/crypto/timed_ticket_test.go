package crypto_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestTimedTicketInteroperability(t *testing.T) {
	const salt = "agent-call-files:download"
	now := time.Unix(1798500000, 0)
	p := crypto.Preview{Secret: "go-api-test-secret", Timeout: time.Minute}
	// itsdangerous.URLSafeTimedSerializer from the Python API environment.
	cases := []struct{ ticket, payload string }{
		{"eyJuYW1lIjoi5paH5LmmIn0.azLuoA.EVbs--3MccFwFyrMuzAX__wIStA", `{"name":"文书"}`},
		{".eJyrVspLzE1VslJKHOFAqRYASCxkXA.azLuoA.xSK3LZJdkTzggqRb1GfuiQOTETM", `{"name":"` + strings.Repeat("a", 256) + `"}`},
	}
	for _, tc := range cases {
		signed, err := p.SealTicket(salt, []byte(tc.payload), now)
		if err != nil || tc.ticket[0] != '.' && signed != tc.ticket {
			t.Fatal("serializer drift", err)
		}
		for _, value := range []string{tc.ticket, signed} {
			data, err := p.OpenTicket(salt, value, now.Add(time.Minute))
			if err != nil || string(data) != tc.payload {
				t.Fatal(err)
			}
			for _, age := range []int{-1, 61} {
				if _, err := p.OpenTicket(salt, value, now.Add(time.Duration(age)*time.Second)); !errors.Is(err, crypto.ErrTicketExpired) {
					t.Fatal(err)
				}
			}
			if _, err := p.OpenTicket("agent-call-files:upload", value, now); !errors.Is(err, crypto.ErrTicket) {
				t.Fatal(err)
			}
			if _, err := p.OpenTicket(salt, value+"b", now); !errors.Is(err, crypto.ErrTicket) {
				t.Fatal(err)
			}
		}
	}
}
