package domain

import (
	"fmt"
	"mime"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Limits struct {
	Entries                int
	Bytes, Archive, Readme int64
}

func (l Limits) TooMany() error {
	return Fail("too_many_files", fmt.Sprintf("skill has more than %d files", l.Entries))
}
func sizeText(n int64) string {
	if n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}
func (l Limits) TooLarge() error {
	return Fail("skill_too_large", "skill is over "+sizeText(l.Bytes)+" uncompressed")
}
func (l Limits) ArchiveTooLarge() error {
	return Fail("archive_too_large", "skill archive is over "+sizeText(l.Archive))
}

type Tree struct {
	Files    []File `json:"files"`
	Expected *int64 `json:"expected_updated_at"`
}

type Operation struct {
	Op       string  `json:"operation"`
	Path     string  `json:"path"`
	Target   *string `json:"target_path"`
	Content  *string `json:"content"`
	Tool     *string `json:"tool_file_id"`
	Mime     *string `json:"mime_type"`
	Size     *int64  `json:"size"`
	Hash     *string `json:"hash"`
	Expected *int64  `json:"expected_updated_at"`
}

func GuessMime(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".py":
		return "text/x-python"
	case ".md", ".markdown":
		return "text/markdown"
	case ".js", ".mjs":
		return "text/javascript"
	case ".ts":
		return "video/mp2t"
	case ".sh":
		return "application/x-sh"
	case ".xml":
		return "application/xml"
	case ".yaml", ".yml", ".toml", ".tsx", ".pyi":
		return "application/octet-stream"
	}
	typ, _, _ := strings.Cut(mime.TypeByExtension(ext), ";")
	if typ == "" {
		return "application/octet-stream"
	}
	return typ
}

func directory(name string) File        { return File{Path: name, Kind: "directory", Size: new(int64)} }
func fileConflict(message string) error { return Fail("file_path_conflict", message) }
func invalid(message string) error      { return Fail("invalid_request", message) }

func (f File) normalized() (File, error) {
	name, err := Path(f.Path)
	if err != nil {
		return File{}, invalid(err.Error())
	}
	f.Path = name
	if utf8.RuneCountInString(name) > 512 || f.Size != nil && *f.Size < 0 || f.Mime != nil && utf8.RuneCountInString(*f.Mime) > 255 {
		return File{}, invalid("invalid skill file")
	}
	switch f.Kind {
	case "directory":
		return directory(name), nil
	case "", "file":
		f.Kind = "file"
	default:
		return File{}, invalid("invalid skill file kind")
	}
	if f.Storage == nil {
		storage := "text"
		if f.Tool != nil {
			storage = "tool_file"
		}
		f.Storage = &storage
	}
	switch *f.Storage {
	case "text":
		if f.Content == nil || f.Tool != nil || strings.ContainsRune(*f.Content, 0) {
			return File{}, invalid("text file content is required and must not include tool_file_id")
		}
		if f.Mime == nil || *f.Mime == "" {
			v := "text/markdown"
			f.Mime = &v
		}
		n, h := int64(len(*f.Content)), Digest([]byte(*f.Content))
		f.Size, f.Hash = &n, &h
	case "tool_file":
		if f.Tool == nil || uuid.Validate(*f.Tool) != nil || f.Content != nil {
			return File{}, invalid("tool_file draft file requires tool_file_id and no inline content")
		}
	default:
		return File{}, invalid("invalid storage")
	}
	return f, nil
}

// BuildTree normalizes paths before checking collisions and counts implicit
// directories against the same entry budget as explicit directories.
func BuildTree(files []File, l Limits) ([]File, error) {
	if len(files) > l.Entries {
		return nil, l.TooMany()
	}
	tree := make(map[string]File, len(files))
	var total int64
	for _, f := range files {
		item, err := f.normalized()
		if err != nil {
			return nil, err
		}
		if _, found := tree[item.Path]; found {
			return nil, Fail("duplicate_file_path", "duplicate skill file path: "+item.Path)
		}
		if item.Size != nil {
			if *item.Size > l.Bytes-total {
				return nil, l.TooLarge()
			}
			total += *item.Size
		}
		tree[item.Path] = item
	}
	if tree[Readme].Content == nil {
		return nil, Fail("missing_skill_md", "skill must contain text SKILL.md")
	}
	for name := range tree {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if f, ok := tree[parent]; ok {
				if f.Kind != "directory" {
					return nil, fileConflict("file path conflicts with child entry: " + parent)
				}
				break
			}
			if len(tree) >= l.Entries {
				return nil, l.TooMany()
			}
			tree[parent] = directory(parent)
		}
	}
	result := make([]File, 0, len(tree))
	for _, item := range tree {
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

func (d Draft) Operation(op Operation) ([]File, error) {
	name, err := Path(op.Path)
	if err != nil {
		return nil, invalid(err.Error())
	}
	if conflict := d.CheckRevision(op.Expected); conflict != nil {
		info := conflict.(*Failure)
		for _, f := range d.Files {
			if f.Path == name {
				info.Details["current_file_hash"] = f.Hash
				info.Details["current_file_path"] = f.Path
				info.Details["current_file_updated_at"] = d.Updated
				if f.Content != nil {
					info.Details["current_file_content"] = *f.Content
				}
			}
		}
		return nil, info
	}
	var target string
	if op.Target != nil {
		target, err = Path(*op.Target)
		if err != nil {
			return nil, invalid(err.Error())
		}
	}
	if op.Op == "rename" {
		if target == "" || name == target {
			return nil, invalid("target_path is required and must be different from path")
		}
		if strings.HasPrefix(target, name+"/") {
			return nil, fileConflict("cannot move a directory into itself")
		}
	}
	next := make([]File, 0, len(d.Files)+1)
	exists := false
	for _, f := range d.Files {
		if op.Op == "rename" && (f.Path == target || strings.HasPrefix(f.Path, target+"/")) {
			return nil, fileConflict("target path already exists")
		}
		if f.Path == name || strings.HasPrefix(f.Path, name+"/") {
			exists = true
			switch op.Op {
			case "delete":
				continue
			case "rename":
				f.Path = target + strings.TrimPrefix(f.Path, name)
			case "mkdir":
				return nil, fileConflict("target path already exists")
			default:
				if f.Path == name {
					continue
				}
			}
		}
		next = append(next, f)
	}
	switch op.Op {
	case "delete", "rename":
		if !exists {
			return nil, &Failure{Status: 404, Code: "skill_file_not_found", Message: "skill draft file was not found"}
		}
	case "mkdir":
		next = append(next, directory(name))
	case "upsert_text", "upsert_tool_file":
		v := File{Path: name, Mime: op.Mime}
		if v.Mime == nil || *v.Mime == "" {
			typ := GuessMime(name)
			v.Mime = &typ
		}
		if op.Op == "upsert_text" {
			if op.Content == nil {
				return nil, invalid("content is required for upsert_text")
			}
			v.Content = op.Content
		} else {
			if op.Tool == nil {
				return nil, invalid("tool_file_id is required for upsert_tool_file")
			}
			v.Tool, v.Size, v.Hash = op.Tool, op.Size, op.Hash
		}
		next = append(next, v)
	default:
		return nil, invalid("unsupported skill draft file operation")
	}
	return next, nil
}

var nameLine = regexp.MustCompile("(?m)^name:[\\t ]*.*$")

// Save an author's work even if the YAML is currently incomplete. Valid fields
// flow back into the draft. Publication revalidates the full header.
func (s *Skill) SyncDraft(content string) (string, error) {
	h, err := parse(content)
	if err != nil {
		return content, nil
	}
	name, nameErr := Name(str(h.root, "name"))
	display := h.override()
	if nameErr == nil {
		automatic := false
		if strings.HasPrefix(s.Name, Placeholder+"-") && h.draftDisplay() != "" {
			display = h.draftDisplay()
			if display != h.override() {
				content, err = h.encode(display)
				if err != nil {
					return "", err
				}
			}
			name = generatedName(display, nil)
			automatic = true
		} else if !s.Manual && display != "" && display != Untitled {
			name = generatedName(display, nil)
			automatic = true
		}
		if name != s.Name && !automatic {
			s.Manual = true
		}
		if automatic {
			if pos := nameLine.FindStringIndex(content); pos != nil {
				content = content[:pos[0]] + "name: " + name + content[pos[1]:]
			}
		}
		s.Name = name
	}
	if desc := str(h.root, "description"); desc != "" {
		s.Description = truncate(desc, 1024)
	}
	if display != "" {
		s.Display = display
	}
	return content, nil
}
