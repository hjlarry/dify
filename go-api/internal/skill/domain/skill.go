// Package domain describes reusable workspace skills, their draft trees and published snapshots.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
)

const (
	Readme             = "SKILL.md"
	Placeholder        = "untitled-skill"
	Untitled           = "Untitled skill"
	EmptyDraft         = "<!-- dify-skill-empty-draft -->\n"
	DefaultDescription = "Describe what this Skill does and when an Agent should use it."
)

type Failure struct {
	Status  int            `json:"status"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func (e *Failure) Error() string { return e.Message }
func Fail(code, message string) *Failure {
	return &Failure{Status: 400, Code: code, Message: message, Details: map[string]any{}}
}

type Scope struct{ Tenant, Account string }

type Skill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Display     string   `json:"display_name"`
	Icon        string   `json:"icon"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Manual      bool     `json:"name_manually_edited"`
	Visibility  string   `json:"visibility"`
	Published   *string  `json:"latest_published_version_id"`
	Number      *int     `json:"latest_published_version_number"`
	PublishedAt *int64   `json:"latest_published_at"`
	References  int      `json:"reference_count"`
	Creator     *string  `json:"created_by"`
	CreatorName *string  `json:"created_by_name"`
	Updater     *string  `json:"updated_by"`
	UpdaterName *string  `json:"updated_by_name"`
	Created     int64    `json:"created_at"`
	Updated     int64    `json:"updated_at"`
}

type File struct {
	ID      *string `json:"id"`
	Path    string  `json:"path"`
	Kind    string  `json:"kind"`
	Storage *string `json:"storage"`
	Mime    *string `json:"mime_type"`
	Content *string `json:"content"`
	Tool    *string `json:"tool_file_id"`
	Size    *int64  `json:"size"`
	Hash    *string `json:"hash"`
}

type Draft struct {
	Skill
	Files []File `json:"files"`
}

func TextFile(name, mime, content string) File {
	storage, size, digest := "text", int64(len(content)), Digest([]byte(content))
	return File{Path: name, Kind: "file", Storage: &storage, Mime: &mime, Content: &content, Size: &size, Hash: &digest}
}

func Digest(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}

func Tags(values []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	fold := cases.Fold()
	for _, tag := range values {
		tag = truncate(strings.TrimSpace(tag), 32)
		key := fold.String(tag)
		if tag != "" && !seen[key] {
			seen[key] = true
			out = append(out, tag)
		}
	}
	if len(out) > 5 {
		return nil, Fail("too_many_tags", "skill supports at most 5 tags")
	}
	return out, nil
}

func Path(raw string) (string, error) {
	name := path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	if name == "." || name == ".." || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
		return "", Fail("invalid_skill_path", "skill file path is invalid")
	}
	if strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 {
		return "", Fail("invalid_skill_path", "skill file path contains control characters")
	}
	return name, nil
}

var namePattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")
var separators = regexp.MustCompile("[^a-z0-9]+")

func Name(input string) (string, error) {
	name := strings.TrimSpace(input)
	var message string
	switch {
	case name == "":
		message = "config asset name must not be blank"
	case name == "." || name == "..":
		message = "config asset name must not be '.' or '..'"
	case strings.ContainsAny(name, "/\\"):
		message = "config asset name must be a single path segment"
	case strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0:
		message = "config asset name must not contain control characters"
	case !namePattern.MatchString(name):
		message = fmt.Sprintf("config skill name '%s' must match %s", name, namePattern)
	case strings.HasSuffix(name, "-") || strings.Contains(name, "--"):
		message = "skill name must not start/end with '-' or contain consecutive '-'"
	case strings.Contains(name, "_"):
		message = "skill name must use '-' instead of '_'"
	default:
		return name, nil
	}
	return "", Fail("invalid_skill_name", message)
}

func generatedName(display string, taken map[string]bool) string {
	base := strings.Trim(separators.ReplaceAllString(strings.ToLower(display), "-"), "-")
	base = strings.Trim(truncate(base, 64), "-")
	if base == "" {
		base = Placeholder
	}
	return uniqueName(base, taken)
}

func uniqueName(base string, taken map[string]bool) string {
	candidate := base
	for n := 2; taken[candidate]; n++ {
		suffix := "-" + strconv.Itoa(n)
		candidate = strings.TrimRight(truncate(base, 64-len(suffix)), "-") + suffix
	}
	return candidate
}

type Create struct {
	Name        *string  `json:"name"`
	Display     *string  `json:"display_name"`
	Icon        string   `json:"icon"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

func NewDraft(in Create) (Draft, error) {
	s := Skill{ID: uuid.NewString(), Display: Untitled, Icon: in.Icon, Description: in.Description, Visibility: "workspace", Manual: in.Name != nil}
	var err error
	if in.Name == nil {
		s.Name = Placeholder + "-" + uuid.NewString()[:8]
	} else {
		s.Name, err = Name(*in.Name)
		if err != nil {
			return Draft{}, err
		}
		s.Display = s.Name
		if s.Description == "" {
			s.Description = DefaultDescription
		}
	}
	if in.Display != nil && *in.Display != "" {
		s.Display = *in.Display
	}
	if s.Icon == "" {
		s.Icon = "📄"
	}
	s.Tags, err = Tags(in.Tags)
	if err != nil {
		return Draft{}, err
	}
	content := EmptyDraft
	if s.Manual || s.Display != Untitled {
		content, err = s.Markdown("")
		if err != nil {
			return Draft{}, err
		}
	}
	return Draft{Skill: s, Files: []File{TextFile(Readme, "text/markdown", content)}}, nil
}

func (d Draft) Duplicate(names []string) (Draft, error) {
	taken := make(map[string]bool, len(names))
	for _, name := range names {
		taken[name] = true
	}
	// Reserve space for the copy suffix even on the longest allowed names.
	suffix := "-copy"
	for n := 2; ; n++ {
		candidate := strings.TrimRight(truncate(d.Name, 64-len(suffix)), "-") + suffix
		if !taken[candidate] {
			d.Name = candidate
			break
		}
		suffix = "-copy-" + strconv.Itoa(n)
	}
	s := Skill{ID: uuid.NewString(), Name: d.Name, Display: truncate(d.Display, 121) + " (copy)", Description: d.Description, Tags: d.Tags, Icon: d.Icon, Visibility: "workspace", Manual: true}
	files := make([]File, len(d.Files))
	for i, f := range d.Files {
		f.ID = nil
		if f.Path == Readme && f.Content != nil {
			text, err := s.archiveMarkdown(*f.Content)
			if err != nil {
				return Draft{}, err
			}
			f = TextFile(Readme, "text/markdown", text)
		}
		files[i] = f
	}
	return Draft{Skill: s, Files: files}, nil
}
