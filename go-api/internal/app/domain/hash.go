package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// GraphHash implements the persisted optimistic concurrency token. Python
// hashes json.dumps({"graph": graph}, sort_keys=True) with a "None" suffix.
// Features and variables are deliberately outside the editor's hash.
func GraphHash(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var graph map[string]any
	if err := dec.Decode(&graph); err != nil {
		return "", err
	}
	if graph == nil || dec.Decode(new(any)) != io.EOF {
		return "", errors.New("graph must be a single object")
	}
	return contentHash(map[string]any{"graph": graph})
}

func contentHash(value map[string]any) (string, error) {
	var text strings.Builder
	if err := pyjson.SortedASCII(&text, value); err != nil {
		return "", err
	}
	text.WriteString("None")
	sum := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(sum[:]), nil
}
