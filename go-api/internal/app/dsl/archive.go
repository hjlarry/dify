package dsl

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"gopkg.in/yaml.v3"
)

// All portable archives use root-level files. No uploaded name becomes
// a local path. Count compressed input and expanded content independently.
type packageIndex map[string]*zip.File

func indexPackage(r io.ReaderAt, size, limit int64, entries int) (packageIndex, error) {
	if size > limit {
		return nil, ErrAgentSize
	}
	if size <= 0 || entries < 1 {
		return nil, ErrPackage
	}
	z, err := zip.NewReader(r, size)
	if err != nil || len(z.File) == 0 || len(z.File) > entries {
		return nil, ErrPackage
	}
	fold := cases.Fold()
	seen := map[string]bool{}
	index := packageIndex{}
	remaining := uint64(limit)
	for _, f := range z.File {
		name := f.Name
		if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, func(c rune) bool { return c < 0x20 }) >= 0 {
			return nil, ErrPackage
		}
		key := fold.String(name)
		if seen[key] || !f.Mode().IsRegular() || f.Flags&1 != 0 || f.Method != zip.Store && f.Method != zip.Deflate || f.UncompressedSize64 > 0 && f.CompressedSize64 == 0 {
			return nil, ErrPackage
		}
		seen[key] = true
		if f.UncompressedSize64 > remaining {
			return nil, ErrAgentSize
		}
		remaining -= f.UncompressedSize64
		index[name] = f
	}
	return index, nil
}

// Bind every byte read to a declared size and digest. The extra byte catches
// overflow and makes zip finish its own CRC verification. A file may be
// revisited during import, so recheck it when copying to storage too.
func copyMember(dst io.Writer, f *zip.File, expected, limit int64, digest string) error {
	if f == nil || expected < 0 {
		return ErrPackage
	}
	if limit < 0 || f.UncompressedSize64 > uint64(limit) {
		return ErrAgentSize
	}
	if f.UncompressedSize64 != uint64(expected) {
		return ErrPackage
	}
	r, err := f.Open()
	if err != nil {
		return ErrPackage
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	if digest != "" {
		dst = io.MultiWriter(dst, h)
	}
	n, err := io.Copy(dst, io.LimitReader(r, expected+1))
	if err != nil || n != expected {
		return ErrPackage
	}
	if digest != "" && hex.EncodeToString(h.Sum(nil)) != digest {
		return ErrPackage
	}
	return nil
}

func readMember(f *zip.File, limit int) ([]byte, error) {
	if f == nil {
		return nil, ErrPackage
	}
	var buf bytes.Buffer
	if err := copyMember(&buf, f, int64(f.UncompressedSize64), int64(limit), ""); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Package metadata has stricter YAML rules than standalone workflow DSL.
// Validate the tree before resolving it, so aliases cannot expand it.
func packageYAML(raw []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var root, extra yaml.Node
	if dec.Decode(&root) != nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode || dec.Decode(&extra) != io.EOF {
		return ErrPackage
	}
	if !packageNode(root.Content[0], 0) {
		return ErrPackage
	}
	var obj map[string]any
	if root.Decode(&obj) != nil || decodeObject(obj, dst) != nil {
		return ErrPackage
	}
	return nil
}

func packageNode(node *yaml.Node, depth int) bool {
	if depth > 128 || node.Kind == yaml.AliasNode {
		return false
	}
	// PyYAML's SafeLoader also recognizes the YAML 1.1 boolean forms.
	// Explicitly quoted or tagged strings retain their type.
	if node.Kind == yaml.ScalarNode && node.Style == 0 && node.ShortTag() == "!!str" {
		switch node.Value {
		case "yes", "Yes", "YES", "on", "On", "ON":
			node.Tag, node.Value = "!!bool", "true"
		case "no", "No", "NO", "off", "Off", "OFF":
			node.Tag, node.Value = "!!bool", "false"
		}
	}
	for _, child := range node.Content {
		if !packageNode(child, depth+1) {
			return false
		}
	}
	if node.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			k := node.Content[i]
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || seen[k.Value] {
				return false
			}
			seen[k.Value] = true
		}
	}
	return true
}
