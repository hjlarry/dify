//go:build webinterop

package acceptance_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// This extra check needs the existing web checkout and its Node modules.
// The normal binary suite also exercises the SSE boundary without Node.
func TestStudioFragmentPublication(t *testing.T) {
	d, stop, app, changes := fragmentJourney(t)
	dir := t.TempDir()
	data, err := json.Marshal(object{"input": json.RawMessage(canvasInput), "changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "changes.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	js, err := os.ReadFile("web/fragment.mjs")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "--input-type=module", "-")
	cmd.Dir = "../../../web"
	cmd.Stdin = bytes.NewReader(js)
	cmd.Env = append(cmd.Environ(), "CANVAS_DIRECTORY="+dir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Studio canvas failed: %v\n%s", err, output)
	}
	graph, err := os.ReadFile(filepath.Join(dir, "graph.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := "apps/" + app
	d.JSON("POST", path+"/workflows/draft", object{"graph": json.RawMessage(graph), "features": object{}}, 200)
	d.JSON("POST", path+"/workflows/publish", object{}, 200)
	key := d.JSON("POST", path+"/api-keys", object{}, 201)["token"].(string)
	stop()
	d.start("api")
	run := d.runApp(key)
	d.history(app, run, key, 1)
}
