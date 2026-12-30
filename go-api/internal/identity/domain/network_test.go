package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestNetworkCurrentIP(t *testing.T) {
	for _, tt := range []struct {
		client, policy string
		want           bool
	}{
		{"192.0.2.4", "192.0.2.9/24", true},
		{"192.0.2.4", "192.0.2.5", false},
		{"192.0.2.4", "192.0.2.4", true},
		{"192.0.2.4", "::ffff:192.0.2.3/120", true},
		{"::ffff:192.0.2.4", "::ffff:192.0.2.4", true},
		{"::ffff:192.0.2.4", "192.0.2.0/024", true},
		{"::ffff:192.0.2.4", "::/0", false},
		{"2001:db8::1", "2001:db8:1::/48", false},
		{"2001:db8::1", "2001:db8:1::/32", true},
		{"2001:db8::1", "0.0.0.0/0", false},
	} {
		if got, err := AllowsClientIP([]string{tt.policy}, tt.client); err != nil || got != tt.want {
			t.Error(tt, got, err)
		}
	}
	for _, policy := range []string{"", "bad", " 192.0.2.1", "::ffff:192.0.2.1/95", "::1/129", "fe80::1%lo/64", "192.0.2.1/255.255.255.0", "192.0.2.1/33", "192.0.2.1/+1", "192.0.2.1/1/1", "192.0.2.1/", "192.0.2.1/２４", "192.0.2.1/" + strings.Repeat("9", 100)} {
		if got, err := AllowsClientIP([]string{"0.0.0.0/0", policy}, "192.0.2.4"); got || !errors.Is(err, ErrNetworkPolicy) {
			t.Error(policy, got, err)
		}
	}
	for _, ip := range []string{"fe80::1%en0", "localhost", "192.0.2.4:80", ""} {
		if got, err := AllowsClientIP([]string{"::/0", "0.0.0.0/0"}, ip); got || !errors.Is(err, ErrNetworkPolicy) {
			t.Error(ip)
		}
	}
	if got, err := AllowsClientIP(nil, "192.0.2.1"); got || !errors.Is(err, ErrNetworkPolicy) {
		t.Error(got, err)
	}
}
