package config

import "testing"

func TestHTTPRequestNode(t *testing.T) {
	for _, v := range []string{"CONNECT", "READ", "WRITE"} {
		t.Setenv("HTTP_REQUEST_MAX_"+v+"_TIMEOUT", "42")
	}
	t.Setenv("HTTP_REQUEST_MAX_WRITE_TIMEOUT", "-1")
	t.Setenv("HTTP_REQUEST_NODE_SSL_VERIFY", "true")
	t.Setenv("SSRF_DEFAULT_MAX_RETRIES", "2")
	if got := HTTPRequestNode(); got != (HTTPNode{Connect: 42, Read: 42, Write: 600, Verify: true, Retries: 2}) {
		t.Fatal(got)
	}
}
