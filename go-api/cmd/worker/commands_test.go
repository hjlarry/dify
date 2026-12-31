package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

// Compare the flags of each migrated command to the live Click capture.
// End-to-end tests cover their effects and intentional safety restrictions.
func TestMaintenanceHelp(t *testing.T) {
	b, err := os.ReadFile("../../internal/acceptance/testdata/surface/commands.tsv")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			t.Fatal("invalid command inventory")
		}
		// The dedicated plugin installer belongs to the removed application mode.
		if fields[2] != "commands.plugin.install_rag_pipeline_plugins" {
			declared[fields[0]] = fields[3]
		}
	}
	all := maps.Clone(maintenanceCommands)
	for name, run := range dataMigrationCommands {
		all["data-migrate "+name] = run
	}
	for name, run := range knowledgeSpaceCommands {
		all["knowledge-fs-control-space "+name] = run
	}
	for name := range declared {
		if all[name] == nil {
			t.Errorf("missing retained maintenance command %s", name)
		}
	}
	for name, run := range all {
		t.Run(name, func(t *testing.T) {
			var params []struct{ Args []string }
			if err := json.Unmarshal([]byte(declared[name]), &params); err != nil {
				t.Fatal("missing 1.21.1 definition", err)
			}
			var help bytes.Buffer
			if err := run(t.Context(), config.Config{}, slog.Default(), name, []string{"--help"}, &help); !errors.Is(err, flag.ErrHelp) {
				t.Fatal("expected help before connecting to storage", err)
			}
			accepted := map[string]bool{}
			for line := range strings.SplitSeq(help.String(), "\n") {
				if strings.HasPrefix(line, "  -") {
					accepted[strings.Fields(line)[0]] = true
				}
			}
			for _, param := range params {
				for _, arg := range param.Args {
					if strings.HasPrefix(arg, "-") && !accepted["-"+strings.TrimLeft(arg, "-")] {
						t.Errorf("missing operator flag %s", arg)
					}
				}
			}
		})
	}
}
