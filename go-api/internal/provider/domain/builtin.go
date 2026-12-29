package domain

import (
	_ "embed"
	"encoding/json"
	"maps"
	"slices"
)

// Bundled tools use their short provider names and run in the workflow host.
// Keep their identities distinct from the daemon's langgenius/<name> plugins.
//
//go:embed builtin.json
var bundledSource []byte

var bundledTools = func() map[string]json.RawMessage {
	var declarations map[string]json.RawMessage
	if err := json.Unmarshal(bundledSource, &declarations); err != nil {
		panic(err)
	}
	return declarations
}()

func BundledNames() []string     { return slices.Sorted(maps.Keys(bundledTools)) }
func IsBundled(name string) bool { return bundledTools[name] != nil }

// Return a fresh declaration because runtime tools may specialize parameters.
func BundledProvider(name string) (ToolProvider, bool) {
	raw, ok := bundledTools[name]
	if !ok {
		return ToolProvider{}, false
	}
	var declaration Object
	if err := json.Unmarshal(raw, &declaration); err != nil {
		panic(err)
	}
	return ToolProvider{ID: ID{Name: name}, Declaration: declaration}, true
}
