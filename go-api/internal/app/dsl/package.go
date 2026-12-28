package dsl

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
)

var ErrPackage = errors.New("Invalid App package")

type entry struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	SHA  string `json:"sha256"`
}

type manifest struct {
	Format  string         `json:"format"`
	Version int            `json:"format_version"`
	Apps    []entry        `json:"apps"`
	Agents  map[string]any `json:"agent_resources,omitempty"`
	Icons   []any          `json:"icons,omitempty"`
	Tools   []any          `json:"workflow_tools,omitempty"`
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
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) != 2 {
		return nil, ErrPackage
	}
	files := make(map[string]*zip.File)
	for _, f := range z.File {
		if !f.Mode().IsRegular() || f.Flags&1 != 0 || strings.ContainsAny(f.Name, "/\\\x00") || files[f.Name] != nil || !(strings.HasSuffix(f.Name, ".yaml") || strings.HasSuffix(f.Name, ".yml")) {
			return nil, ErrPackage
		}
		files[f.Name] = f
	}
	header, err := readMember(files["manifest.yaml"], 1<<20)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := Decode(header, &m); err != nil || m.Format != "dify.app" || (m.Version != 1 && m.Version != 2) || len(m.Apps) != 1 || len(m.Agents)+len(m.Tools)+len(m.Icons) > 0 {
		return nil, ErrPackage
	}
	app := m.Apps[0]
	if strings.EqualFold(app.Path, "manifest.yaml") || app.Size < 1 || app.Size > MaxSize {
		return nil, ErrPackage
	}
	data, err := readMember(files[app.Path], app.Size)
	if err != nil || describe(app.Path, data) != app {
		return nil, ErrPackage
	}
	return data, nil
}

func readMember(f *zip.File, limit int) ([]byte, error) {
	if f == nil || f.UncompressedSize64 > uint64(limit) {
		return nil, ErrPackage
	}
	r, err := f.Open()
	if err != nil {
		return nil, ErrPackage
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil || len(b) > limit {
		return nil, ErrPackage
	}
	return b, nil
}
