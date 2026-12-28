package crypto_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestSystemOAuthClient(t *testing.T) {
	// Synthetic record produced by api/core/tools/utils/system_encryption.py.
	const record = "CYEaR5zKb/zFrH1vnGBhjB+UZzt7jLpefZhgnn9dPbQ8j3ig0SP3cgHidJY+I+8TTN7ENtVKRp8LcD0KCJ1BFm0ocwn/Y5Q3wf5icfjD+ZU="
	values, err := crypto.DecryptSystemParams("synthetic-test", record)
	if err != nil || values["client_id"] != "go-dify" || values["client_secret"] != "test-only" {
		t.Fatal("incompatible record", err)
	}
	if _, err = crypto.DecryptSystemParams("another-instance", record); err == nil {
		t.Fatal("accepted wrong deployment")
	}
	for _, v := range []string{"", "*", "dGVzdA=="} {
		if _, err = crypto.DecryptSystemParams("synthetic-test", v); err == nil {
			t.Fatal("invalid record")
		}
	}
}
