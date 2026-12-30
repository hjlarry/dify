//go:build webinterop

package acceptance_test

import (
	"os/exec"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSwaggerUI(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	cmd := exec.CommandContext(t.Context(), "node", "web/docs.mjs", d.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Swagger UI: %v: %s", err, out)
	}
	t.Logf("%s", out)
}
