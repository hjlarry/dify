package dsl

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var ErrPackage = errtext.New("Invalid App package")

type entry struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	SHA  string `json:"sha256"`
}

type agentGroup struct {
	Skills []agentMember `json:"skills,omitempty"`
	Files  []agentMember `json:"files,omitempty"`
}

type manifest struct {
	Format  string                `json:"format"`
	Version int                   `json:"format_version"`
	Apps    []entry               `json:"apps"`
	Agents  map[string]agentGroup `json:"agent_resources,omitempty"`
	Icons   []agentMember         `json:"icons,omitempty"`
	Tools   []domain.PackagedTool `json:"workflow_tools,omitempty"`
}

func (app entry) validPath() bool {
	return !strings.EqualFold(app.Path, "manifest.yaml") && (strings.HasSuffix(app.Path, ".yaml") || strings.HasSuffix(app.Path, ".yml"))
}

func describe(path string, payload []byte) entry {
	return entry{path, len(payload), fmt.Sprintf("%x", sha256.Sum256(payload))}
}

func Pack(payload []byte) ([]byte, error) {
	if len(payload) > MaxSize {
		return nil, ErrSize
	}
	app := describe("app.yaml", payload)
	header, err := Encode(manifest{Format: "dify.app", Version: 2, Apps: []entry{app}})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, file := range []struct {
		path string
		data []byte
	}{{"manifest.yaml", header}, {app.Path, payload}} {
		w, err := archive.Create(file.path)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Unpack indexes members in memory, never extracts uploads to disk. Reject
// resource-bearing packages until every referenced member can be imported.
func Unpack(raw []byte) ([]byte, error) {
	if len(raw) > MaxSize+1<<20 {
		return nil, ErrSize
	}
	files, err := indexPackage(bytes.NewReader(raw), int64(len(raw)), MaxSize+1<<20, 2)
	if err != nil || len(files) != 2 {
		return nil, ErrPackage
	}
	header, err := readMember(files["manifest.yaml"], 1<<20)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := packageYAML(header, &m); err != nil || m.Format != "dify.app" || (m.Version != 1 && m.Version != 2) || len(m.Apps) != 1 || len(m.Agents)+len(m.Tools)+len(m.Icons) > 0 {
		return nil, ErrPackage
	}
	app := m.Apps[0]
	if !app.validPath() || app.Size < 1 || app.Size > MaxSize {
		return nil, ErrPackage
	}
	data, err := readMember(files[app.Path], app.Size)
	if err != nil || describe(app.Path, data) != app || packageYAML(data, new(map[string]any)) != nil {
		return nil, ErrPackage
	}
	return data, nil
}
