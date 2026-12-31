package domain

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"gopkg.in/yaml.v3"
)

// AgentArchive is an attached configuration asset, independent of the
// workspace skill catalog. Its identity comes from the archive itself.
type AgentArchive struct {
	Name, Description, Hash string
	Data                    []byte
}

func invalidAgentZip() error { return Fail("invalid_archive", "skill archive is not a valid zip") }

type inspectedAgentSkill struct {
	AgentArchive
	text  string
	files map[string]*zip.File
	size  int64
}

// InspectAgentArchive reads the skill identity and counts all uncompressed
// members, including files outside the selected root. An enclosing Agent
// package must keep the original zip bytes and charge their full size.
func (l Limits) InspectAgentArchive(data []byte, filename string) (string, int64, error) {
	v, err := l.inspectAgentSkill(data, filename)
	if err != nil {
		return "", 0, err
	}
	return v.Name, v.size, nil
}

func (l Limits) inspectAgentSkill(data []byte, filename string) (inspectedAgentSkill, error) {
	var out inspectedAgentSkill
	switch strings.ToLower(path.Ext(filename)) {
	case ".skill", ".zip":
	default:
		return out, Fail("unsupported_extension", "skill must be one of .zip, .skill")
	}
	if len(data) == 0 {
		return out, Fail("empty_archive", "skill archive is empty")
	}
	if int64(len(data)) > l.Archive {
		return out, Fail("archive_too_large", "skill archive exceeds size limit")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return out, invalidAgentZip()
	}
	files, err := l.agentMembers(data, z)
	if err != nil {
		return out, err
	}
	doc := files[Readme]
	if doc.UncompressedSize64 > uint64(l.Readme) {
		return out, Fail("skill_md_too_large", "SKILL.md exceeds size limit")
	}
	r, err := doc.Open()
	if err != nil {
		return out, invalidAgentZip()
	}
	raw, err := io.ReadAll(io.LimitReader(r, int64(doc.UncompressedSize64)+1))
	if closeErr := r.Close(); err == nil {
		err = closeErr
	}
	if err != nil || uint64(len(raw)) != doc.UncompressedSize64 {
		return out, invalidAgentZip()
	}
	if !utf8.Valid(raw) {
		return out, Fail("skill_md_not_utf8", "SKILL.md must be UTF-8 encoded")
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	if err = out.readIdentity(text); err != nil {
		return out, err
	}
	out.text, out.files = text, files
	for _, f := range z.File {
		if !f.FileInfo().IsDir() {
			out.size += int64(f.UncompressedSize64)
		}
	}
	return out, nil
}

func (l Limits) AgentArchive(data []byte, filename, requested string) (AgentArchive, error) {
	inspected, err := l.inspectAgentSkill(data, filename)
	if err != nil {
		return AgentArchive{}, err
	}
	out, files, text := inspected.AgentArchive, inspected.files, inspected.text
	if requested != "" && requested != out.Name {
		return out, Fail("skill_name_mismatch", "skill package name must match the requested config skill name")
	}
	var buf bytes.Buffer
	dest := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		w, err := dest.Create(name)
		if err != nil {
			return out, invalidAgentZip()
		}
		if name == Readme {
			_, err = io.WriteString(w, text)
		} else {
			f := files[name]
			src, e := f.Open()
			if e != nil {
				return out, invalidAgentZip()
			}
			n, e := io.Copy(w, io.LimitReader(src, int64(f.UncompressedSize64)+1))
			if closeErr := src.Close(); e == nil {
				e = closeErr
			}
			if e != nil || uint64(n) != f.UncompressedSize64 {
				return out, invalidAgentZip()
			}
		}
		if err != nil {
			return out, invalidAgentZip()
		}
	}
	if err = dest.Close(); err != nil {
		return out, invalidAgentZip()
	}
	if int64(buf.Len()) > l.Archive {
		return out, Fail("archive_too_large", "normalized skill archive exceeds size limit")
	}
	out.Data = buf.Bytes()
	out.Hash = Digest(out.Data)
	return out, nil
}

func (l Limits) agentMembers(data []byte, z *zip.Reader) (map[string]*zip.File, error) {
	if len(z.File) > l.Entries {
		return nil, Fail("too_many_entries", "skill archive has too many files")
	}
	left := l.Bytes
	var candidates int
	root := ""
	var files []entry
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, err := agentMemberName(data, f)
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(name, "\x00\\") {
			return nil, Fail("unsafe_path", "skill archive contains an unsafe path")
		}
		name = path.Clean(name)
		if !f.Mode().IsRegular() || name == "." || name == ".." || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
			return nil, Fail("unsafe_path", "skill archive contains an unsafe path")
		}
		if f.UncompressedSize64 > 0 && f.CompressedSize64 == 0 || f.Flags&1 != 0 {
			return nil, Fail("invalid_archive", "skill package has invalid ZIP metadata")
		}
		if f.UncompressedSize64 > uint64(left) {
			return nil, Fail("archive_too_large", "skill archive uncompressed size exceeds limit")
		}
		left -= int64(f.UncompressedSize64)
		files = append(files, entry{name, f})
		if path.Base(name) == Readme {
			d := strings.Count(name, "/")
			if d == 1 {
				candidates++
			}
			if root == "" || d < strings.Count(root, "/") || d == strings.Count(root, "/") && utf8.RuneCountInString(name) < utf8.RuneCountInString(root) {
				root = name
			}
		}
	}
	if root == "" {
		return nil, Fail("missing_skill_md", "skill archive must contain a SKILL.md")
	}
	prefix := strings.TrimSuffix(root, Readme)
	out := make(map[string]*zip.File, len(files))
	for _, file := range files {
		name, ok := strings.CutPrefix(file.name, prefix)
		if !ok {
			if strings.Count(prefix, "/") == 1 && candidates == 1 {
				continue
			}
			return nil, Fail("files_outside_skill_root", "skill package must contain exactly one skill; multiple skill folders in one archive are not supported")
		}
		if out[name] != nil {
			return nil, Fail("duplicate_member_path", "skill archive contains duplicate normalized paths")
		}
		out[name] = file.file
	}
	return out, nil
}

func (p *AgentArchive) readIdentity(text string) error {
	if strings.TrimSpace(text) == "" {
		return Fail("empty_skill_md", "SKILL.md is empty")
	}
	lines := strings.Split(text, "\n")
	if strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) != "---" {
				continue
			}
			h, err := parse("---\n" + strings.Join(lines[1:i], "\n") + "\n---\n")
			if err != nil {
				return Fail("invalid_frontmatter", "SKILL.md frontmatter is not valid YAML")
			}
			p.Name, p.Description = agentField(h.root, "name"), agentField(h.root, "description")
			break
		}
	}
	if p.Name == "" {
		return Fail("missing_skill_name", "SKILL.md frontmatter name is required")
	}
	if !namePattern.MatchString(p.Name) || strings.HasSuffix(p.Name, "-") || strings.Contains(p.Name, "_") || strings.Contains(p.Name, "--") {
		return Fail("invalid_skill_name", "SKILL.md frontmatter name must be lowercase letters, numbers, and hyphens only, must not start or end with a hyphen, and must be at most 64 characters")
	}
	if p.Description == "" {
		return Fail("missing_skill_description", "SKILL.md frontmatter description is required")
	}
	if utf8.RuneCountInString(p.Description) > 1024 {
		return Fail("invalid_skill_description", "SKILL.md frontmatter description must be at most 1024 characters")
	}
	return nil
}

// The central directory and local header must identify the same byte name
// before lossy decoding. Local ZIP64 extras can differ from central extras.
func agentMemberName(data []byte, f *zip.File) (string, error) {
	off, err := f.DataOffset()
	if err != nil || off > int64(len(data)) || off < int64(30+len(f.Name)) {
		return "", invalidAgentZip()
	}
	last := int(off) - 30 - len(f.Name)
	base := max(0, last-65535)
	window := data[base : last+4]
	for {
		i := bytes.LastIndex(window, []byte("PK\x03\x04"))
		if i < 0 {
			return "", invalidAgentZip()
		}
		start := base + i
		if int(binary.LittleEndian.Uint16(data[start+26:])) == len(f.Name) && int(binary.LittleEndian.Uint16(data[start+28:])) == last-start {
			if string(data[start+30:start+30+len(f.Name)]) != f.Name {
				return "", invalidAgentZip()
			}
			break
		}
		window = window[:i]
	}
	if f.Flags&0x800 == 0 {
		name, _ := charmap.CodePage437.NewDecoder().String(f.Name)
		return name, nil
	}
	return string([]rune(f.Name)), nil
}

// Agent packages accept numeric YAML names such as 2024, whereas workspace
// drafts validate a string. Follow the package reader's scalar conversion.
func agentField(root *yaml.Node, key string) string {
	v := value(root, key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return ""
	}
	if v.Style == 0 && legacyBool(v.Value) {
		switch strings.ToLower(v.Value) {
		case "yes", "on":
			return "True"
		}
		return ""
	}
	switch v.Tag {
	case "!!str":
		return strings.TrimSpace(v.Value)
	case "!!int", "!!float", "!!bool":
		var scalar any
		if v.Decode(&scalar) == nil {
			switch scalar {
			case false, 0, uint64(0), float64(0):
				return ""
			case true:
				return "True"
			}
			return fmt.Sprint(scalar)
		}
	}
	return ""
}

// StagedArchive stays internal until the owning Agent draft and its ToolFile
// row are committed together. Never serialize its storage key.
type StagedArchive struct {
	ID, Key, Name, Description, Hash string `json:"-"`
	Size                             int32  `json:"-"`
}
